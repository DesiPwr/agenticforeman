package app

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// rerouteFixture is routeFixture whose plans are recorded as planned runs,
// with how they start, and whose runs start as afm run's do, recording
// their options.
type rerouteFixture struct {
	*routeFixture
	from   store.Run // the API run T-2 stalled in
	starts chan cli.RunOptions
}

func newRerouteFixture(t *testing.T) *rerouteFixture {
	t.Helper()
	f := &rerouteFixture{routeFixture: newRouteFixture(t), starts: make(chan cli.RunOptions, 4)}
	ctx := context.Background()
	f.b.plan = func(ctx context.Context, o cli.PlanOptions, _ io.Writer) error {
		f.mu.Lock()
		f.made = append(f.made, o)
		f.mu.Unlock()
		r, err := f.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: o.By, State: store.RunPlanned, Repo: o.GitHubRepo})
		if err != nil {
			return err //nolint:wrapcheck // a test's store
		}
		tickets := make([]plan.Ticket, len(o.Tickets))
		for i, k := range o.Tickets {
			tickets[i] = plan.Ticket{Key: k, Repo: o.GitHubRepo}
		}
		body, err := json.Marshal(plan.Derive(nil, tickets, nil))
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := f.st.SavePlan(ctx, r.ID, string(body)); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return keepPlanStart(ctx, f.st, r, o)
	}
	f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		f.starts <- o
		r, err := f.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
		if err != nil {
			return store.Run{}, nil, err //nolint:wrapcheck // as above
		}
		if err := f.st.SetRunState(ctx, r.ID, store.RunRunning); err != nil {
			return store.Run{}, nil, err //nolint:wrapcheck // as above
		}
		r.State = store.RunRunning
		return r, func(ctx context.Context) error { <-ctx.Done(); return nil }, nil
	}
	from, err := f.st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "ann", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	f.from = from
	return f
}

// A run that finds its T-2 belongs in o/web, which kept project
// web holds and no run builds, has it planned there and the run started,
// asking no person.
func TestARerouteToAKeptProjectPlansAndStartsARun(t *testing.T) {
	t.Parallel()
	f := newRerouteFixture(t)
	ctx := context.Background()
	rr, ok := f.b.readier(f.from.ID).(scheduler.Rerouter)
	if !ok {
		t.Fatal("the server's readier does not reroute")
	}
	said, err := rr.Reroute(ctx, "T-2", "o/web")
	if err != nil || !strings.Contains(said, "o/web") || !strings.Contains(said, "web") {
		t.Fatalf("Reroute = %q, %v; want it planned on o/web", said, err)
	}
	select {
	case o := <-f.starts:
		if o.GitHubRepo != "o/web" || !slices.Equal(o.Tickets, []string{"T-2"}) || o.Base != "trunk" || o.Project != "Billing" {
			t.Errorf("started %+v, want a run of T-2 on o/web's trunk in Billing", o)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no run started for T-2")
	}
	r, err := f.st.LatestShownRun(ctx, "Billing", "o/web")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := f.st.GetPlan(ctx, r.ID)
	if err != nil || !saved.Approved() || !strings.Contains(saved.ApprovedBy, "afm") {
		t.Errorf("the new run's plan = %+v, %v; want approved by afm", saved, err)
	}
	if ds, err := f.st.RepoOpenPersonDecisions(ctx, f.from.ID); err != nil || len(ds) != 0 {
		t.Errorf("open decisions = %+v, %v; want none", ds, err)
	}
}

// With a run already building o/web, the ticket joins it.
func TestARerouteJoinsARunAlreadyOnTheRepo(t *testing.T) {
	t.Parallel()
	f := newRerouteFixture(t)
	ctx := context.Background()
	live, err := f.st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "ann", State: store.RunRunning, Repo: "o/web"})
	if err != nil {
		t.Fatal(err)
	}
	f.b.mu.Lock()
	f.b.active[live.ID] = func() {}
	f.b.mu.Unlock()
	said, err := f.b.readier(f.from.ID).(scheduler.Rerouter).Reroute(ctx, "T-2", "o/web")
	if err != nil || !strings.Contains(said, "run "+itoa(live.ID)) {
		t.Fatalf("Reroute = %q, %v; want it added to run %d", said, err, live.ID)
	}
	evs, err := f.st.ListKindEvents(ctx, live.ID, scheduler.EventTicketAdded)
	if err != nil || len(evs) != 1 || evs[0].Subject != "T-2" {
		t.Errorf("added to run %d: %+v, %v; want T-2", live.ID, evs, err)
	}
	if len(f.made) != 0 {
		t.Errorf("made plans %+v, want none", f.made)
	}
}

// With no kept project for the repo, the ticket stays in To Do
// and Home names it, the repo and how to add the project.
func TestARerouteWithNoProjectLeavesItForHome(t *testing.T) {
	t.Parallel()
	f := newRerouteFixture(t)
	ctx := context.Background()
	said, err := f.b.readier(f.from.ID).(scheduler.Rerouter).Reroute(ctx, "T-3", "o/mobile")
	if err != nil || !strings.Contains(said, "afm project add") {
		t.Fatalf("Reroute = %q, %v; want it to say how to add the project", said, err)
	}
	h, err := f.b.Home(ctx)
	if err != nil || len(h.Unplaced) != 1 || h.Unplaced[0].Ticket != "T-3" || h.Unplaced[0].Repo != "o/mobile" {
		t.Errorf("Home's unplaced = %+v, %v; want T-3 needing o/mobile", h.Unplaced, err)
	}
	if got, err := f.tr.Get(ctx, "T-3"); err != nil || got.Status != "Todo" {
		t.Errorf("T-3 = %+v, %v; want still Todo", got, err)
	}
}
