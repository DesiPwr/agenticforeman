package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// neverStartedRun stores a run that was planned and never started: a plan of
// XY-3304 then XY-3305, which builds on it, and no ticket records.
func neverStartedRun(t *testing.T, st *store.Store) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "Roles", StartedBy: "n", State: store.RunPlanned, Repo: "o/web"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "XY-3304", Title: "feat(roles): the roles API", Produces: []string{"roles-api"}, Size: "M"},
		{Key: "XY-3305", Title: "feat(roles): the roles page", Consumes: []string{"roles-api"}, BuildsOn: []string{"XY-3304"}, Size: "S"},
	}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBackendTicketOfANeverStartedRunIsItsPlanView(t *testing.T) {
	t.Parallel()
	desc := "The roles page.\n\n## Acceptance criteria\n* lists every role\n* a role opens\n  its users\n\n## Notes\nnone"
	tr := fakeTracker{tickets: map[string]tracker.Ticket{"XY-3305": {Key: "XY-3305", Title: "the roles page", URL: "https://t/XY-3305", Description: desc}}}
	tests := []struct {
		name       string
		tr         fakeTracker
		criteria   []string
		source     string
		url        string
		reasonText string
	}{
		{name: "tracker read", tr: tr, criteria: []string{"lists every role", "a role opens its users"}, source: "description", url: "https://t/XY-3305"},
		{name: "tracker unreadable", tr: fakeTracker{err: errors.New("no LINEAR_API_KEY")}, criteria: []string{}, reasonText: "no LINEAR_API_KEY"},
		{name: "no criteria", tr: fakeTracker{tickets: map[string]tracker.Ticket{"XY-3305": {Key: "XY-3305", URL: "https://t/XY-3305", Description: "just do it"}}},
			criteria: []string{}, url: "https://t/XY-3305", reasonText: "no Acceptance criteria"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			r := neverStartedRun(t, f.st)
			f.b.cfg.Tracker = func() (ticketGetter, error) { return tt.tr, nil }
			p := plannedTicketOf(t, f.b, r.ID, "XY-3305")
			if !strings.Contains(p.CriteriaReason, tt.reasonText) || (tt.reasonText == "") != (p.CriteriaReason == "") {
				t.Errorf("criteria reason = %q, want it to contain %q", p.CriteriaReason, tt.reasonText)
			}
			p.CriteriaReason = ""
			want := api.PlannedTicket{Summary: "feat(roles): the roles page", Criteria: tt.criteria, CriteriaSource: tt.source,
				Repo: "o/web", Role: "consumer", Size: "S", Produces: []string{}, Consumes: []string{"roles-api"},
				DependsOn: []string{}, BuildsOn: []string{"XY-3304"}, WaitsForTickets: []string{"XY-3304"},
				WaitsForContracts: []string{"roles-api"}, BuildsOnBase: []string{}, Order: 2, Of: 2, URL: tt.url,
				Waits: []string{"Waits for the roles-api contract, which XY-3304 writes (a contract)",
					"Waits for XY-3304 to merge: it builds on XY-3304's code (a blocker)"}}
			if !reflect.DeepEqual(p, want) {
				t.Errorf("Planned = %+v\nwant      %+v", p, want)
			}
		})
	}
}

// A planned ticket's repo is its own, from the plan, not the run's; a plan
// saved before tickets carried one falls back to the run's (above).
func TestBackendPlannedTicketRepoComesFromTheTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{}, nil }
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "Roles", StartedBy: "n", State: store.RunPlanned, Repo: "o/web"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "XY-3304", Title: "the roles API", Repo: "o/api", Size: "M"}}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if got := plannedTicketOf(t, f.b, r.ID, "XY-3304"); got.Repo != "o/api" {
		t.Errorf("Planned.Repo = %q, want the ticket's o/api", got.Repo)
	}
}

// plannedTicketOf is the plan's view GET /tickets/{key} gives of key in a
// run, failing the test unless the ticket is planned.
func plannedTicketOf(t *testing.T, b *backend, runID int64, key string) api.PlannedTicket {
	t.Helper()
	got, err := b.Ticket(context.Background(), api.RunRef(runID), key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != key || got.RunID != runID || got.State != api.TicketPlanned || got.Planned == nil {
		t.Fatalf("Ticket = %+v, want %s planned in run %d", got, key, runID)
	}
	return *got.Planned
}

func TestBackendTicketInNeitherThePlanNorTheRunIsNotFound(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := neverStartedRun(t, f.st)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{}, nil }
	for _, ref := range []api.RunRef{api.RunRef(r.ID), api.RunRef(f.run.ID)} {
		_, err := f.b.Ticket(context.Background(), ref, "XY-9999")
		if !errors.Is(err, api.ErrNotFound) || !strings.Contains(err.Error(), fmt.Sprintf("run %d", ref)) {
			t.Errorf("Ticket(run %d) err = %v, want not found naming the run", ref, err)
		}
	}
}

func TestBackendPlannedTicketHasNoAgentsAndItsTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := neverStartedRun(t, f.st)
	f.b.cfg.Tracker = func() (ticketGetter, error) {
		return fakeTracker{tickets: map[string]tracker.Ticket{"XY-3305": {Key: "XY-3305", Title: "t", URL: "u"}}}, nil
	}
	ctx := context.Background()
	if ss, err := f.b.TicketAgents(ctx, api.RunRef(r.ID), "XY-3305"); err != nil || len(ss) != 0 {
		t.Errorf("TicketAgents = %v, %v; want none", ss, err)
	}
	if tt, err := f.b.TicketTracker(ctx, api.RunRef(r.ID), "XY-3305"); err != nil || tt.URL != "u" {
		t.Errorf("TicketTracker = %+v, %v; want the tracker's ticket", tt, err)
	}
	if _, err := f.b.TicketAgents(ctx, api.RunRef(r.ID), "XY-9999"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("TicketAgents of a ticket in no plan: err = %v, want not found", err)
	}
}

// TestEveryTicketLinkOnAPlanPageOpens walks every ticket a plan page links
// to, in a planned, approved, running and stopped run, against a real
// server: each ticket's page and the calls it makes answer.
func TestEveryTicketLinkOnAPlanPageOpens(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{err: errors.New("offline")}, nil }
	runs := runsInEveryState(t, f.st)
	s, err := api.NewServer(f.b, api.ServerConfig{Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	for name, id := range runs {
		var pv api.PlanView
		if code := getJSON(t, srv.URL, fmt.Sprintf("/runs/%d/plan", id), &pv); code != http.StatusOK || len(pv.Tickets) != 2 {
			t.Fatalf("plan of the %s run: %d, %d tickets", name, code, len(pv.Tickets))
		}
		for _, pt := range pv.Tickets {
			for _, path := range []string{"/tickets/%s?run=%d", "/tickets/%s/agents?run=%d", "/tickets/%s/tracker?run=%d"} {
				p := fmt.Sprintf(path, pt.Key, id)
				if code := getJSON(t, srv.URL, p, nil); code != http.StatusOK {
					t.Errorf("%s run: GET %s = %d, want 200", name, p, code)
				}
			}
		}
	}
}

// runsInEveryState stores a never-started run's plan in a planned, an
// approved, a running and a stopped run, and returns their IDs by state.
// The running and stopped runs started building only XY-3304.
func runsInEveryState(t *testing.T, st *store.Store) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	runs := map[string]int64{}
	for _, state := range []string{"planned", "approved", store.RunRunning, store.RunStopped} {
		r := neverStartedRun(t, st)
		runs[state] = r.ID
		if state == "planned" {
			continue
		}
		if err := st.ApprovePlan(ctx, r.ID, "n"); err != nil {
			t.Fatal(err)
		}
		if state == "approved" {
			continue
		}
		if err := st.SetRunState(ctx, r.ID, state); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-3304", State: "building", Branch: "afm/xy-3304"}); err != nil {
			t.Fatal(err)
		}
	}
	return runs
}

// getJSON GETs path from the server at base with the test token, reads the
// body into v on a 200 when v is not nil, and returns the status.
func getJSON(t *testing.T, base, path string, v any) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if v != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}
