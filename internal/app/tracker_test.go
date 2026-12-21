package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeTracker answers with whole tickets, or with err.
type fakeTracker struct {
	tickets map[string]tracker.Ticket
	err     error
}

func (f fakeTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	if f.err != nil {
		return tracker.Ticket{}, f.err
	}
	t, ok := f.tickets[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("ticket %s: not found", key)
	}
	return t, nil
}

func TestBackendTicketTracker(t *testing.T) {
	t.Parallel()
	desc := "Fix the refund.\n\n## Acceptance criteria\n* a criterion\n\n## After merge\n" +
		"- Repair the one invoice on staging.\n* Add the row read back to the pull request.\n\n## Notes\nnot a step\n"
	full := tracker.Ticket{Key: "DEV-28", Title: "fix(billing): keep the tax line", URL: "https://linear.app/x/DEV-28",
		Status: "In Review", Description: desc}
	tests := []struct {
		name     string
		tr       fakeTracker
		key      string
		want     api.TrackerTicket
		reasonIn string
	}{
		{name: "read from the tracker", tr: fakeTracker{tickets: map[string]tracker.Ticket{"DEV-28": full}}, key: "DEV-28",
			want: api.TrackerTicket{Key: "DEV-28", Title: full.Title, URL: full.URL, Status: "In Review",
				AfterMerge: []string{"Repair the one invoice on staging.", "Add the row read back to the pull request."}}},
		{name: "no after-merge steps", key: "DEV-28",
			tr:   fakeTracker{tickets: map[string]tracker.Ticket{"DEV-28": {Key: "DEV-28", Title: "t", Status: "Done", Description: "just do it"}}},
			want: api.TrackerTicket{Key: "DEV-28", Title: "t", Status: "Done"}},
		{name: "tracker unreachable keeps the plan's title", key: "DEV-28", tr: fakeTracker{err: errors.New("no LINEAR_API_KEY")},
			want: api.TrackerTicket{Key: "DEV-28", Title: "the plan's title"}, reasonIn: "no LINEAR_API_KEY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			titledPlan(t, f.st, f.run)
			f.b.cfg.Tracker = func() (ticketGetter, error) { return tt.tr, nil }
			got, err := f.b.TicketTracker(context.Background(), api.Latest, tt.key)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.Reason, tt.reasonIn) || (tt.reasonIn == "") != (got.Reason == "") {
				t.Errorf("reason = %q, want it to contain %q", got.Reason, tt.reasonIn)
			}
			got.Reason = ""
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("TicketTracker = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestBackendTicketTrackerOfATicketNotInTheRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{}, nil }
	if _, err := f.b.TicketTracker(context.Background(), api.Latest, "DEV-99"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestBackendTicketTrackerSaysWhenTheTrackerCannotOpen(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Tracker = func() (ticketGetter, error) { return nil, ErrNoLinearKey }
	got, err := f.b.TicketTracker(context.Background(), api.Latest, "DEV-28")
	if err != nil || got.Key != "DEV-28" || !strings.Contains(got.Reason, ErrNoLinearKey.Error()) {
		t.Fatalf("TicketTracker = %+v, %v; want the reason the tracker could not open", got, err)
	}
}

func TestAfterMergeSteps(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, desc string
		want       []string
	}{
		{"none", "Do the thing.\n## Notes\n- a note", nil},
		{"a heading with a comma", "### After merge, by a person\nRepair the row through the app.\n", []string{"Repair the row through the app."}},
		{"bold heading, numbered steps", "**After merge**\n1. Run the backfill.\n2) Read it back.\n\n# Next\n- no", []string{"Run the backfill.", "Read it back."}},
		{"after-merge with a hyphen", "## After-merge steps\n- one\n", []string{"one"}},
		{"not a heading", "Run it after merge.\n- no", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := afterMergeSteps(tt.desc); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("afterMergeSteps = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBackendTicketShowsItsMergeCommit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		evs  []store.Event
		want string
	}{
		{name: "not merged", want: ""},
		{name: "merged by a person in afm", evs: []store.Event{{Kind: EventOperatorMerged, Body: "merged #8 (squash) as 4f2c9e1"}}, want: "4f2c9e1"},
		{name: "merged by a named person in afm", evs: []store.Event{{Kind: EventOperatorMerged, Body: "merged #8 (squash) by naresh as 4f2c9e1"}}, want: "4f2c9e1"},
		{name: "merged on GitHub", evs: []store.Event{{Kind: "pr_merged", Body: "pull request 8 merged as abc1234"}}, want: "abc1234"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			ctx := context.Background()
			for _, e := range tt.evs {
				e.RunID, e.Subject = f.run.ID, "DEV-28"
				if _, err := f.st.AppendEvent(ctx, e); err != nil {
					t.Fatal(err)
				}
			}
			tk, err := f.b.Ticket(ctx, api.Latest, "DEV-28")
			if err != nil || tk.MergeCommit != tt.want {
				t.Fatalf("Ticket = %+v, %v; want merge commit %q", tk, err, tt.want)
			}
		})
	}
}

// titledPlan replaces r's plan with one whose DEV-28 has a title.
func titledPlan(t *testing.T, st *store.Store, r store.Run) {
	t.Helper()
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{{Key: "DEV-28", Title: "the plan's title"}}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(context.Background(), r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
}
