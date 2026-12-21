package app

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// routeTracker is a file tracker holding T-1, an API ticket in o/r, T-2 a
// web ticket in o/web that T-1 blocks, and T-3 a ticket in o/mobile, all
// ready in Billing.
func routeTracker(t *testing.T) *filetracker.Tracker {
	t.Helper()
	tr, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "T", Statuses: []string{"Todo", "In Progress", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, nt := range []tracker.NewTicket{
		{Project: "Billing", Status: "Todo", Title: "Invoice API", Description: "Repo: o/r\n\n" + pickedCriteria},
		{Project: "Billing", Status: "Todo", Title: "Invoice page", Description: "Repo: o/web\n\n" + pickedCriteria},
		{Project: "Billing", Status: "Todo", Title: "Invoice screen", Description: "Repo: o/mobile\n\n" + pickedCriteria},
	} {
		if _, err := tr.Create(ctx, nt); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.Link(ctx, "T-1", "T-2", tracker.LinkBlocks); err != nil {
		t.Fatal(err)
	}
	return tr
}

// keptRepoOptions are a kept project's run options for repo, cloned at a
// folder with make lint and make test, on base.
func keptRepoOptions(t *testing.T, repo, base string) api.RunOptions {
	t.Helper()
	return api.RunOptions{Team: "T", GitHubRepo: repo, Repo: repoWith(t, "lint:\n\ttrue\ntest:\n\ttrue\n"), Base: base, Remote: "origin",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Checks: []string{"make test"}, TimeCap: time.Hour, CheckTimeout: time.Hour, Poll: time.Minute}
}

// routeFixture is a server keeping a project for o/web, whose plans are
// recorded rather than made, reading routeTracker.
type routeFixture struct {
	*backendFixture
	tr   *filetracker.Tracker
	mu   sync.Mutex
	made []cli.PlanOptions
}

func newRouteFixture(t *testing.T) *routeFixture {
	t.Helper()
	f := &routeFixture{backendFixture: newBackendFixture(t), tr: routeTracker(t)}
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return f.tr, nil }
	f.b.plan = func(_ context.Context, o cli.PlanOptions, w io.Writer) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.made = append(f.made, o)
		if _, err := io.WriteString(w, "Plan for run of "+o.GitHubRepo+"\n"); err != nil {
			return fmt.Errorf("write the plan: %w", err)
		}
		return nil
	}
	if _, err := f.b.CreateProject(context.Background(), api.Project{Name: "web", Options: keptRepoOptions(t, "o/web", "trunk")}); err != nil {
		t.Fatal(err)
	}
	return f
}

// apiPlan is afm plan of keys from o/r's checkout.
func apiPlan(t *testing.T, keys ...string) cli.PlanOptions {
	t.Helper()
	ro := keptRepoOptions(t, "o/r", "dev")
	return cli.PlanOptions{Mode: cli.PlanMake, Team: "T", GitHubRepo: "o/r", Repo: ro.Repo, Base: "dev", ReadyState: "Todo",
		UsageMax: 0.7, Tickets: keys, Run: &ro, By: "ann"}
}

// A plan from o/r of a ticket in o/r and one in o/web, which a
// kept project holds, plans each in a run on its own repo, each on its
// own base, and says which run each went to. The web ticket keeps its
// blocker, so it waits for the API ticket to merge.
func TestAPlanOfTicketsInTwoKeptReposMakesTwoRuns(t *testing.T) {
	t.Parallel()
	f := newRouteFixture(t)
	res, err := f.b.Plan(context.Background(), apiPlan(t, "T-1", "T-2"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.made) != 2 {
		t.Fatalf("made %d plans (%+v), want one per repo", len(f.made), f.made)
	}
	own, web := f.made[0], f.made[1]
	if own.GitHubRepo != "o/r" || !slices.Equal(own.Tickets, []string{"T-1"}) || own.Run == nil || !slices.Equal(own.Run.Tickets, []string{"T-1"}) ||
		own.Base != "dev" {
		t.Errorf("o/r's plan = %+v, want T-1 alone on dev", own)
	}
	if web.GitHubRepo != "o/web" || !slices.Equal(web.Tickets, []string{"T-2"}) || web.ProjectName != "web" || web.Base != "trunk" ||
		web.Run == nil || web.Run.GitHubRepo != "o/web" || web.Run.Base != "trunk" || !slices.Equal(web.Run.Tickets, []string{"T-2"}) ||
		web.Project != "Billing" {
		t.Errorf("o/web's plan = %+v, run %+v; want T-2 alone in project web's repo on trunk, in Billing", web, web.Run)
	}
	for _, want := range []string{"T-1 in o/r", "T-2 in o/web (kept project web)", "afm plan --approve --project \"Billing\" --github-repo o/web"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("plan text lacks %q:\n%s", want, res.Text)
		}
	}
	set, err := f.tr.ListReady(context.Background(), tracker.Query{Keys: []string{"T-2"}, State: "Todo"})
	if err != nil || len(set.Blocked) != 1 || !slices.Equal(set.Blocked[0].By, []string{"T-1"}) {
		t.Errorf("T-2 = %+v, %v; want it blocked by T-1, so its run waits for T-1 to merge", set, err)
	}
}

// A ticket needing a repo no kept project holds is in no run,
// stays in To Do, and the plan and Home say which ticket, which repo and
// how to add the project. Once one is kept, a later plan picks it up with
// no change in the tracker.
func TestATicketWhoseRepoHasNoProjectStaysInToDo(t *testing.T) {
	t.Parallel()
	f := newRouteFixture(t)
	ctx := context.Background()
	res, err := f.b.Plan(ctx, apiPlan(t, "T-1", "T-3"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.made) != 1 || !slices.Equal(f.made[0].Tickets, []string{"T-1"}) {
		t.Fatalf("made %+v, want one plan of T-1 alone", f.made)
	}
	for _, want := range []string{"T-3", "o/mobile", "afm project add"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("plan text lacks %q:\n%s", want, res.Text)
		}
	}
	if got, err := f.tr.Get(ctx, "T-3"); err != nil || got.Status != "Todo" {
		t.Errorf("T-3 = %+v, %v; want still Todo", got, err)
	}
	h, err := f.b.Home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Unplaced) != 1 || h.Unplaced[0].Ticket != "T-3" || h.Unplaced[0].Repo != "o/mobile" || !strings.Contains(h.Unplaced[0].How, "afm project add") {
		t.Fatalf("Home's unplaced = %+v, want T-3 needing o/mobile, saying how to add it", h.Unplaced)
	}
	laterPlanPlacesIt(t, f)
}

// laterPlanPlacesIt keeps a project for o/mobile and plans T-3 again: it
// goes to a run on o/mobile, and Home no longer lists it.
func laterPlanPlacesIt(t *testing.T, f *routeFixture) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, api.Project{Name: "mobile", Options: keptRepoOptions(t, "o/mobile", "main")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.Plan(ctx, apiPlan(t, "T-3")); err != nil {
		t.Fatal(err)
	}
	if last := f.made[len(f.made)-1]; last.GitHubRepo != "o/mobile" || !slices.Equal(last.Tickets, []string{"T-3"}) {
		t.Errorf("the later plan = %+v, want T-3 in o/mobile", last)
	}
	if h, err := f.b.Home(ctx); err != nil || len(h.Unplaced) != 0 {
		t.Errorf("Home's unplaced after T-3 was planned = %+v, %v; want none", h.Unplaced, err)
	}
}

// The web run's plan of T-2 keeps its blocker T-1, planned in the
// API's run, and the tracker lists T-2 blocked until T-1 is done, so the
// web run starts it only once T-1 has merged (the scheduler holds a ticket
// the tracker lists blocked: TestPlannedTicketWaitingOnABlockerIsQueuedSayingSo).
func TestADependencyAcrossRunsIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOpts(t, t.TempDir())
	o.Team, o.Tickets = "T", []string{"T-2"}
	tr := routeTracker(t)
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("consumes")}}
	_, p, err := makePlan(ctx, st, o, planNames{}, tr, rt, io.Discard)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if e, ok := p.Ticket("T-2"); !ok || !slices.Equal(e.DependsOn, []string{"T-1"}) {
		t.Errorf("T-2 = %+v, want it depending on T-1", e)
	}
	set, err := tr.ListReady(ctx, tracker.Query{Keys: []string{"T-2"}, State: "Todo"})
	if err != nil || len(set.Ready) != 0 || len(set.Blocked) != 1 {
		t.Fatalf("T-2 listed as %+v, %v; want blocked while T-1 is not done", set, err)
	}
	if err := tr.MoveTo(ctx, "T-1", "Done"); err != nil {
		t.Fatal(err)
	}
	if set, err := tr.ListReady(ctx, tracker.Query{Keys: []string{"T-2"}, State: "Todo"}); err != nil || len(set.Ready) != 1 {
		t.Errorf("T-2 once T-1 merged = %+v, %v; want ready", set, err)
	}
}

// A plan whose tickets are all in its run's repos is made as before: one
// plan, as it was asked.
func TestAPlanInItsOwnRepoIsOnePlan(t *testing.T) {
	t.Parallel()
	f := newRouteFixture(t)
	o := apiPlan(t, "T-1", "T-2")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: repoWith(t, "lint:\n\ttrue\ntest:\n\ttrue\n")}}
	if _, err := f.b.Plan(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(f.made) != 1 || !slices.Equal(f.made[0].Tickets, []string{"T-1", "T-2"}) {
		t.Errorf("made %+v, want one plan of both", f.made)
	}
}

// A ticket's routing names the run's own repo, then its files and a
// blocker note. The plan from that repo plans it there rather than leaving
// it out for want of a kept project.
func TestATicketRoutedToTheRunsRepoWithReasonTextIsPlanned(t *testing.T) {
	t.Parallel()
	f := newRouteFixture(t)
	ctx := context.Background()
	routing := "etl-jobs (`fleet_flow/repository/mixins/_plate_hand_overs.py`; " +
		"`export_flow/repository/postgres.py` `apply_plate_hand_overs`). " +
		"Blocked by the core-services rule, which must merge first."
	tk, err := f.tr.Create(ctx, tracker.NewTicket{Project: "Billing", Status: "Todo", Title: "Parcel hand overs",
		Description: "Repo: " + routing + "\n\n" + pickedCriteria})
	if err != nil {
		t.Fatal(err)
	}
	ro := keptRepoOptions(t, "o/etl-jobs", "main")
	o := cli.PlanOptions{Mode: cli.PlanMake, Team: "T", GitHubRepo: "o/etl-jobs", Repo: ro.Repo, Base: "main", ReadyState: "Todo",
		UsageMax: 0.7, Tickets: []string{tk.Key}, Run: &ro, By: "ann"}
	res, err := f.b.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.made) != 1 || f.made[0].GitHubRepo != "o/etl-jobs" || !slices.Equal(f.made[0].Tickets, []string{tk.Key}) {
		t.Fatalf("made %+v, want one plan of %s in o/etl-jobs", f.made, tk.Key)
	}
	if strings.Contains(res.Text, "afm project add") || strings.Contains(res.Text, "left in") {
		t.Errorf("plan text leaves %s out:\n%s", tk.Key, res.Text)
	}
	if h, err := f.b.Home(ctx); err != nil || len(h.Unplaced) != 0 {
		t.Errorf("Home's unplaced = %+v, %v; want none", h.Unplaced, err)
	}
}
