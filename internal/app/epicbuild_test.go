package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// buildFixture is the shop epic started, a kept project for its repo, and
// fakes for planning and starting runs that record what they are given.
// The fake plan records a planned run of the plan's tickets, as the
// architect's would; the fake start builds nothing.
type buildFixture struct {
	*epicFixture
	mu     sync.Mutex
	plans  []cli.PlanOptions
	starts []cli.RunOptions
}

func newBuildFixture(t *testing.T) *buildFixture {
	t.Helper()
	return newBuildFixtureOf(t, shopWrites(noQuestions))
}

// newBuildFixtureOf is newBuildFixture with drafting writing writes.
func newBuildFixtureOf(t *testing.T, writes map[string]map[string]string) *buildFixture {
	t.Helper()
	f := &buildFixture{epicFixture: newEpicFixture(t, noQuestions)}
	f.agents.writes = writes
	f.start(t)
	keepShopProject(t, f.b)
	f.b.cfg.Events = (&fakeEvents{}).source
	f.b.plan = func(ctx context.Context, o cli.PlanOptions, _ io.Writer) error {
		f.mu.Lock()
		f.plans = append(f.plans, o)
		f.mu.Unlock()
		r, err := f.b.st.CreateRun(ctx, store.Run{Epic: o.Project, StartedBy: o.By, State: store.RunPlanned, Repo: o.GitHubRepo,
			BuilderAllow: strings.Join(o.BuilderAllow, "\n")})
		if err != nil {
			return err
		}
		var ts []plan.Ticket
		for _, k := range o.Tickets {
			ts = append(ts, plan.Ticket{Key: k})
		}
		p := plan.Derive(nil, ts, nil)
		p.Picked = o.Tickets
		body, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("encode plan: %w", err)
		}
		return f.b.st.SavePlan(ctx, r.ID, string(body))
	}
	f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		f.mu.Lock()
		f.starts = append(f.starts, o)
		f.mu.Unlock()
		r, err := f.b.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
		if err != nil {
			return store.Run{}, nil, err
		}
		return r, func(context.Context) error { return nil }, nil
	}
	return f
}

// keepShopProject keeps the project "shop", whose repo is acme/shop: the
// shop epic's drafts are for the repo "shop".
func keepShopProject(t *testing.T, b *backend) {
	t.Helper()
	p, err := api.Project{Name: "shop", Options: api.RunOptions{GitHubRepo: "acme/shop", Repo: t.TempDir(), Team: "SHOP",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "main", Remote: "origin", Checks: []string{"make test"}, Builders: 2}}.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func (f *buildFixture) build(t *testing.T, o api.EpicBuildOptions) api.Epic {
	t.Helper()
	e, err := f.b.BuildEpic(context.Background(), shopEpic, o)
	if err != nil {
		t.Fatal(err)
	}
	f.b.wg.Wait()
	return e
}

func (f *buildFixture) recorded() ([]cli.PlanOptions, []cli.RunOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.plans), slices.Clone(f.starts)
}

// Start building shows only once every draft is created and no build of
// the epic is under way; the PRD's badge shows from the start.
func TestStartBuildingShowsOnlyWhenDraftsAreCreatedAndNothingBuilds(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	ctx := context.Background()
	e := f.epic(t)
	if e.Stage != api.EpicDraftsReady || e.CanBuild || e.ReadAt == nil {
		t.Fatalf("drafts waiting: stage %q, can build %v, read at %v; want drafts ready, no button, the PRD's read time",
			e.Stage, e.CanBuild, e.ReadAt)
	}
	if _, err := f.b.BuildEpic(ctx, shopEpic, api.EpicBuildOptions{Project: "shop"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("BuildEpic with drafts waiting = %v, want a conflict", err)
	}
	f.approveAll(t)
	e = f.epic(t)
	if e.Stage != api.EpicReadyToBuild || !e.CanBuild || !slices.Equal(e.ToBuild, []string{"SHOP-1", "SHOP-2"}) || e.BuildRun != 0 {
		t.Fatalf("drafts created: %+v, to build %q, can build %v; want ready to build both", e.EpicRow, e.ToBuild, e.CanBuild)
	}
	r, err := f.b.st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: store.RunRunning, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	e = f.epic(t)
	if e.Stage != api.EpicBuilding || e.CanBuild || e.BuildRun != r.ID || e.BuildRunState != store.RunRunning {
		t.Errorf("a run building: stage %q, can build %v, run %d (%s); want building in run %d, no button",
			e.Stage, e.CanBuild, e.BuildRun, e.BuildRunState, r.ID)
	}
	if _, err := f.b.BuildEpic(ctx, shopEpic, api.EpicBuildOptions{Project: "shop"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("BuildEpic with a run building = %v, want a conflict", err)
	}
	if plans, _ := f.recorded(); len(plans) != 0 {
		t.Errorf("a refused build planned %+v", plans)
	}
}

// Start building plans exactly the epic's created tickets as one run with
// the first-time defaults kept, and starts nothing until a person approves
// the plan; approving it starts the run of those tickets.
func TestStartBuildingPlansTheEpicsTicketsAndBuildsOnlyOnceApproved(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	f.approveAll(t)
	e := f.build(t, api.EpicBuildOptions{Project: "shop", By: "ann"})
	if !e.Planning && e.BuildRun == 0 {
		t.Errorf("after Start building: %+v; want it planning or planned", e.EpicRow)
	}
	plans, starts := f.recorded()
	if len(plans) != 1 {
		t.Fatalf("plans = %+v, want one", plans)
	}
	p := plans[0]
	if p.Mode != cli.PlanMake || p.Project != shopEpic || p.GitHubRepo != "acme/shop" || !slices.Equal(p.Tickets, []string{"SHOP-1", "SHOP-2"}) {
		t.Errorf("plan = %+v; want a plan of exactly SHOP-1 and SHOP-2 in acme/shop, for %s", p, shopEpic)
	}
	if len(starts) != 0 {
		t.Fatalf("a run started before its plan was approved: %+v", starts)
	}
	e = f.epic(t)
	want := api.EpicBuildOptions{Project: "shop", Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95, By: "ann"}
	if e.Stage != api.EpicPlanWaiting || e.CanBuild || e.BuildRunState != store.RunPlanned || e.BuildOptions == nil || !reflect.DeepEqual(*e.BuildOptions, want) {
		t.Fatalf("plan waiting: %+v, run %d (%s), options %+v; want plan waiting for approval, defaults kept", e.EpicRow, e.BuildRun, e.BuildRunState, e.BuildOptions)
	}
	if _, err := f.b.ApprovePlan(context.Background(), api.RunRef(e.BuildRun), "ann"); err != nil {
		t.Fatal(err)
	}
	_, starts = f.recorded()
	if len(starts) != 1 {
		t.Fatalf("starts after approval = %+v, want one", starts)
	}
	o := starts[0]
	if o.ProjectName != "shop" || o.Project != shopEpic || !slices.Equal(o.Tickets, []string{"SHOP-1", "SHOP-2"}) || o.AutoApprovePlan {
		t.Errorf("run = %+v; want shop's run of SHOP-1 and SHOP-2, its plan approved by a person", o)
	}
	if o.Builders != 6 || o.UsageMax != 0.93 || o.WeeklyCap != 0.95 || o.Repo == "" || o.Team != "SHOP" {
		t.Errorf("run options builders %d, usage max %v, weekly cap %v, repo %q, team %q; want the defaults over the project's",
			o.Builders, o.UsageMax, o.WeeklyCap, o.Repo, o.Team)
	}
}

// A ticket a new PRD version adds, after the first build, is offered on its
// own and planned into a new run with the kept options.
func TestNewTicketsAreBuiltInANewRun(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	ctx := context.Background()
	f.approveAll(t)
	if err := f.b.st.SetEpicBuild(ctx, store.EpicBuild{Epic: shopEpic, Project: "shop", Builders: 3, UsageMax: 0.9, WeeklyCap: 0.9}); err != nil {
		t.Fatal(err)
	}
	r, err := f.b.st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: store.RunFinished, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"SHOP-1", "SHOP-2"} {
		if err := f.b.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: k, State: "review"}); err != nil {
			t.Fatal(err)
		}
	}
	if e := f.epic(t); e.Stage != api.EpicBuilding || e.CanBuild || len(e.ToBuild) != 0 || e.BuildRun != r.ID {
		t.Fatalf("built once, in review: %+v, to build %q; want building, nothing new to build", e.EpicRow, e.ToBuild)
	}
	publishDoc(t, f.origin, strings.Replace(shopV10, "Version: 1.0", "Version: 1.1", 1)+"\n### 3 Ship\n\nOrders ship in a day.\n")
	checkNow(t, f.b)
	f.approveAll(t)
	f.approveAll(t)
	e := f.epic(t)
	if e.Stage != api.EpicReadyToBuild || !e.CanBuild || len(e.ToBuild) != 1 || e.Created != 3 {
		t.Fatalf("a new ticket created: %+v, to build %q; want it alone offered", e.EpicRow, e.ToBuild)
	}
	f.build(t, api.EpicBuildOptions{})
	plans, _ := f.recorded()
	if len(plans) != 1 || !slices.Equal(plans[0].Tickets, e.ToBuild) {
		t.Errorf("plans = %+v; want one of %q", plans, e.ToBuild)
	}
}

// The first build needs a project holding the epic's repos and options in
// range; nothing is kept or planned when they are wrong.
func TestStartBuildingRefusesBadOptions(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	f.approveAll(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		o    api.EpicBuildOptions
		want string
	}{
		{"no project", api.EpicBuildOptions{}, "project"},
		{"unknown project", api.EpicBuildOptions{Project: "nope"}, "nope"},
		{"builders", api.EpicBuildOptions{Project: "shop", Builders: -1}, "builders"},
		{"usage max", api.EpicBuildOptions{Project: "shop", UsageMax: 1.5}, "usage max"},
		{"weekly cap", api.EpicBuildOptions{Project: "shop", WeeklyCap: 2}, "weekly cap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.b.BuildEpic(ctx, shopEpic, tc.o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("BuildEpic(%+v) = %v, want a refusal naming %s", tc.o, err, tc.want)
			}
		})
	}
	if _, err := f.b.st.EpicBuild(ctx, shopEpic); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("refused options were kept: %v", err)
	}
	if plans, _ := f.recorded(); len(plans) != 0 {
		t.Errorf("a refused build planned %+v", plans)
	}
}

// twoRepoWrites drafts the shop epic's cart for the repo "shop" and its
// payment for the repo "web".
func twoRepoWrites() map[string]map[string]string {
	w := shopWrites(noQuestions)
	w[intake.RoleDraft][intake.DraftsFile] = strings.Replace(w[intake.RoleDraft][intake.DraftsFile],
		`"title": "Pay", "kind": "consumer", "repo": "shop"`, `"title": "Pay", "kind": "consumer", "repo": "web"`, 1)
	return w
}

// keepShopAndWeb keeps the project "storefront", holding acme/shop and,
// besides it, acme/web.
func keepShopAndWeb(t *testing.T, b *backend) {
	t.Helper()
	p, err := api.Project{Name: "storefront", Options: api.RunOptions{GitHubRepo: "acme/shop", Repo: t.TempDir(), Team: "SHOP",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "main", Remote: "origin", Checks: []string{"make test"},
		OtherRepos: []api.RepoOptions{{GitHubRepo: "acme/web", Repo: t.TempDir()}}}}.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

// An epic whose tickets are for two repos is planned as one run holding
// both, and approving the plan starts that one run with both repos; a
// project holding only one of them is refused.
func TestStartBuildingPlansOneRunAcrossTheEpicsRepos(t *testing.T) {
	t.Parallel()
	f := newBuildFixtureOf(t, twoRepoWrites())
	keepShopAndWeb(t, f.b)
	f.approveAll(t)
	e := f.epic(t)
	slices.Sort(e.Repos)
	if !slices.Equal(e.Repos, []string{"shop", "web"}) || !e.CanBuild || !slices.Equal(e.ToBuild, []string{"SHOP-1", "SHOP-2"}) {
		t.Fatalf("epic repos %q, to build %q, can build %v; want both repos' tickets offered", e.Repos, e.ToBuild, e.CanBuild)
	}
	ctx := context.Background()
	if _, err := f.b.BuildEpic(ctx, shopEpic, api.EpicBuildOptions{Project: "shop"}); !errors.Is(err, api.ErrInvalid) ||
		!strings.Contains(err.Error(), "SHOP-2 was drafted for web") {
		t.Errorf("BuildEpic from a project of one repo = %v, want SHOP-2 refused for its repo", err)
	}
	f.build(t, api.EpicBuildOptions{Project: "storefront", By: "ann"})
	plans, starts := f.recorded()
	if len(plans) != 1 || len(starts) != 0 {
		t.Fatalf("plans %+v, starts %+v; want one plan and no run started", plans, starts)
	}
	p := plans[0]
	if p.GitHubRepo != "acme/shop" || len(p.OtherRepos) != 1 || p.OtherRepos[0].GitHubRepo != "acme/web" ||
		p.OtherRepos[0].Project != "storefront" || !slices.Equal(p.Tickets, []string{"SHOP-1", "SHOP-2"}) {
		t.Errorf("plan = %+v; want one plan of SHOP-1 and SHOP-2 over acme/shop and acme/web, both from storefront", p)
	}
	e = f.epic(t)
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(e.BuildRun), "ann"); err != nil {
		t.Fatal(err)
	}
	_, starts = f.recorded()
	if len(starts) != 1 {
		t.Fatalf("starts after approval = %+v, want one run", starts)
	}
	o := starts[0]
	if o.GitHubRepo != "acme/shop" || len(o.OtherRepos) != 1 || o.OtherRepos[0].GitHubRepo != "acme/web" ||
		!slices.Equal(o.Tickets, []string{"SHOP-1", "SHOP-2"}) {
		t.Errorf("run = %+v; want one run of both tickets over both repos", o)
	}
}

// A project that lacks a repo the epic's tickets are for is refused.
func TestStartBuildingRefusesAProjectWithoutTheEpicsRepo(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	f.approveAll(t)
	p, err := api.Project{Name: "web", Options: api.RunOptions{GitHubRepo: "acme/web", Repo: t.TempDir(), Team: "SHOP",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "main", Remote: "origin", Checks: []string{"make test"}}}.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.BuildEpic(context.Background(), shopEpic, api.EpicBuildOptions{Project: "web"}); !errors.Is(err, api.ErrInvalid) ||
		!strings.Contains(err.Error(), "shop") {
		t.Errorf("BuildEpic from a project of another repo = %v, want it refused naming the repo", err)
	}
}

// keepWebProject keeps a project of acme/web alone, with its own folder,
// base, checks, one-test command and builder patterns.
func keepWebProject(t *testing.T, b *backend, name string) api.Project {
	t.Helper()
	p, err := api.Project{Name: name, Options: api.RunOptions{GitHubRepo: "acme/web", Repo: t.TempDir(), Team: "SHOP",
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "develop", Remote: "origin", Checks: []string{"npm test"}, TestCommand: "npx vitest run {test}",
		BuilderAllow: []string{"Bash(npm *)"}}}.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.CreateProject(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// With no one project holding both of an epic's repos, Start building plans
// one run from each repo's own kept project: each repo takes its project's
// folder, base, checks and builder patterns, the run the builders and
// usage limits sent; the epic keeps which project each repo took.
func TestStartBuildingFromEachReposOwnProject(t *testing.T) {
	t.Parallel()
	f := newBuildFixtureOf(t, twoRepoWrites())
	web := keepWebProject(t, f.b, "web")
	f.approveAll(t)
	repos := []api.EpicRepo{{Repo: "shop", Project: "shop"}, {Repo: "web", Project: "web"}}
	e := f.build(t, api.EpicBuildOptions{Repos: repos, Builders: 3, By: "ann"})
	if e.BuildOptions == nil || e.BuildOptions.Project != "" || !slices.Equal(e.BuildOptions.Repos, repos) || e.BuildOptions.Builders != 3 {
		t.Fatalf("kept options %+v; want each repo's project kept, 3 builders", e.BuildOptions)
	}
	plans, _ := f.recorded()
	if len(plans) != 1 {
		t.Fatalf("plans = %+v, want one", plans)
	}
	p := plans[0]
	wantWeb := api.RepoOptions{GitHubRepo: "acme/web", Repo: web.Options.Repo, Base: "develop", Remote: "origin",
		Checks: []string{"npm test"}, Project: "web"}
	if p.GitHubRepo != "acme/shop" || len(p.OtherRepos) != 1 || !reflect.DeepEqual(p.OtherRepos[0], wantWeb) ||
		!slices.Equal(p.Tickets, []string{"SHOP-1", "SHOP-2"}) || !slices.Contains(p.BuilderAllow, "Bash(npm *)") {
		t.Errorf("plan = %+v; want one plan over acme/shop and web's own acme/web, with web's builder patterns", p)
	}
	if _, err := f.b.ApprovePlan(context.Background(), api.RunRef(f.epic(t).BuildRun), "ann"); err != nil {
		t.Fatal(err)
	}
	_, starts := f.recorded()
	if len(starts) != 1 {
		t.Fatalf("starts after approval = %+v, want one run", starts)
	}
	o := starts[0]
	if o.ProjectName != "shop" || o.GitHubRepo != "acme/shop" || o.Base != "main" || !slices.Equal(o.Checks, []string{"make test"}) ||
		len(o.OtherRepos) != 1 || !reflect.DeepEqual(o.OtherRepos[0], wantWeb) || o.Builders != 3 {
		t.Errorf("run = %+v; want shop's options for acme/shop, web's for acme/web, 3 builders", o)
	}
}

// A repo of the epic left without a kept project, or given one that does
// not hold it, is refused, naming the repo; nothing is kept.
func TestStartBuildingFromEachRepoRefusesAMissingProject(t *testing.T) {
	t.Parallel()
	f := newBuildFixtureOf(t, twoRepoWrites())
	f.approveAll(t)
	for _, repos := range [][]api.EpicRepo{
		{{Repo: "shop", Project: "shop"}},
		{{Repo: "shop", Project: "shop"}, {Repo: "web", Project: "shop"}},
	} {
		_, err := f.b.BuildEpic(context.Background(), shopEpic, api.EpicBuildOptions{Repos: repos})
		if !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), "web") {
			t.Errorf("BuildEpic(%+v) = %v, want web refused", repos, err)
		}
	}
	if _, err := f.b.st.EpicBuild(context.Background(), shopEpic); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("refused options were kept: %v", err)
	}
}
