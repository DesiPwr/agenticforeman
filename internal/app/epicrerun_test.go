package app

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// stoppedEpicRun is a stopped run of the shop epic, built across acme/shop
// and acme/web from each repo's own project, whose approved plan picked
// SHOP-1 and SHOP-2, with SHOP-2 held for a stack failure. The run kept no
// options of its own, as a run can keep no plan start: only the
// epic's build options say how it was built.
func stoppedEpicRun(t *testing.T) (*buildFixture, store.Run) {
	t.Helper()
	ctx := context.Background()
	f := newBuildFixtureOf(t, twoRepoWrites())
	keepWebProject(t, f.b, "web")
	f.approveAll(t)
	f.b.cfg.Queue = func() (ticketQueue, error) { return &fakeQueue{}, nil }
	f.b.cfg.Tracker = func() (ticketGetter, error) { return fakeTracker{tickets: map[string]tracker.Ticket{}}, nil }
	st := f.b.st
	if err := st.SetEpicBuild(ctx, store.EpicBuild{Epic: shopEpic, Builders: 3, UsageMax: 0.9, WeeklyCap: 0.95,
		Repos: []store.EpicBuildRepo{{Repo: "shop", Project: "shop"}, {Repo: "web", Project: "web"}}}); err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: store.RunPlanned, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "SHOP-1"}, {Key: "SHOP-2"}}, nil)
	p.Picked = []string{"SHOP-1", "SHOP-2"}
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "SHOP-2", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunState(ctx, r.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	return f, r
}

// Resuming a held ticket of a stopped cross-repo epic run builds it again
// with the epic's repos and their projects, not an empty project name.
func TestResumingATicketOfAStoppedTwoRepoEpicRunStartsIt(t *testing.T) {
	t.Parallel()
	f, r := stoppedEpicRun(t)
	res, err := f.b.Resume(context.Background(), api.RunRef(r.ID), "SHOP-2", api.ResumeOptions{By: "ana", Note: "Docker is back"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if res.Rerun <= r.ID {
		t.Fatalf("Resume = %+v; want SHOP-2 rerun in a new run", res)
	}
	_, starts := f.recorded()
	if len(starts) != 1 {
		t.Fatalf("starts = %+v, want one", starts)
	}
	o := starts[0]
	if !slices.Equal(o.Tickets, []string{"SHOP-2"}) || o.ProjectName != "shop" || o.GitHubRepo != "acme/shop" ||
		len(o.OtherRepos) != 1 || o.OtherRepos[0].GitHubRepo != "acme/web" || o.OtherRepos[0].Project != "web" || o.Builders != 3 {
		t.Errorf("rerun started with %+v; want SHOP-2 alone over shop's acme/shop and web's acme/web, 3 builders", o)
	}
}

// A run that kept the options it started with is resumed with those, even
// when the epic's build options have changed since.
func TestResumingATicketOfAStoppedEpicRunUsesTheRunsOwnOptions(t *testing.T) {
	t.Parallel()
	f, r := stoppedEpicRun(t)
	ctx := context.Background()
	if _, err := f.b.Resume(ctx, api.RunRef(r.ID), "SHOP-2", api.ResumeOptions{By: "ana"}); err != nil {
		t.Fatalf("first Resume: %v", err)
	}
	_, starts := f.recorded()
	kept := starts[0]
	kept.Builders, kept.Tickets, kept.Pack = 5, []string{"SHOP-1", "SHOP-2"}, ""
	if err := f.b.st.SetRunStart(ctx, r.ID, mustJSON(t, kept)); err != nil {
		t.Fatal(err)
	}
	if err := f.b.st.SetEpicBuild(ctx, store.EpicBuild{Epic: shopEpic}); err != nil {
		t.Fatal(err)
	}
	if err := f.b.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "SHOP-1", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.Resume(ctx, api.RunRef(r.ID), "SHOP-1", api.ResumeOptions{By: "ana"}); err != nil {
		t.Fatalf("Resume with the run's own options: %v", err)
	}
	_, starts = f.recorded()
	if o := starts[len(starts)-1]; !slices.Equal(o.Tickets, []string{"SHOP-1"}) || o.Builders != 5 ||
		len(o.OtherRepos) != 1 || o.OtherRepos[0].GitHubRepo != "acme/web" {
		t.Errorf("rerun started with %+v; want the run's own kept options, 5 builders, for SHOP-1 alone", o)
	}
}
