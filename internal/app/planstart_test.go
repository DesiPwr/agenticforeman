package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// startFixture is a backend whose runs start as afm run's do, the plan's
// run moved to running, and build until the server closes, recording the
// options each start is given.
type startFixture struct {
	*backendFixture
	mu     sync.Mutex
	starts []cli.RunOptions
}

func newStartFixture(t *testing.T) *startFixture {
	t.Helper()
	f := &startFixture{backendFixture: newBackendFixture(t)}
	f.b.start = func(ctx context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		f.mu.Lock()
		f.starts = append(f.starts, o)
		f.mu.Unlock()
		r, err := f.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
		if err != nil {
			return store.Run{}, nil, err
		}
		if err := f.st.SetRunState(ctx, r.ID, store.RunRunning); err != nil {
			return store.Run{}, nil, err
		}
		r.State = store.RunRunning
		return r, func(ctx context.Context) error { <-ctx.Done(); return nil }, nil
	}
	return f
}

func (f *startFixture) started() []cli.RunOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

// planRunOptions are the run options a plan of Next in o/r was made with:
// two repos, each on its own base, three builders and their usage limits.
func planRunOptions(t *testing.T) api.RunOptions {
	t.Helper()
	return api.RunOptions{Project: "Next", Team: "DEV", GitHubRepo: "o/r", Repo: t.TempDir(), Base: "dev", Remote: "origin",
		Checks: []string{"make test"}, ChecksFilled: true, Builders: 3, UsageMax: 0.7, WeeklyCap: 0.9, BuilderAllow: []string{"Bash(npm *)"},
		OtherRepos: []api.RepoOptions{{GitHubRepo: "o/web", Repo: t.TempDir(), Base: "trunk"}}}
}

// plannedWith is a waiting plan of Next in o/r, kept with how it starts.
func plannedWith(t *testing.T, st *store.Store, o api.RunOptions, approveOnly bool) store.Run {
	t.Helper()
	r := plannedRun(t, st, "Next", plan.Ticket{Key: "DEV-50"})
	body, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPlanStart(context.Background(), store.PlanStart{RunID: r.ID, Options: string(body), ApproveOnly: approveOnly}); err != nil {
		t.Fatal(err)
	}
	return r
}

// Approving a plan in the UI starts exactly one run, with the options the
// plan was made with, and the plan page then shows that run building.
// Approving it again starts none.
func TestApprovingAPlanStartsItsRunOnce(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	want := planRunOptions(t)
	r := plannedWith(t, f.st, want, false)
	v, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann")
	if err != nil {
		t.Fatal(err)
	}
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts after approval = %+v, want one", starts)
	}
	got := starts[0]
	if got.Project != "Next" || got.GitHubRepo != "o/r" || got.Repo != want.Repo || got.Base != "dev" || got.Builders != 3 ||
		got.UsageMax != 0.7 || got.WeeklyCap != 0.9 || !slices.Equal(got.BuilderAllow, want.BuilderAllow) ||
		!reflect.DeepEqual(got.OtherRepos, want.OtherRepos) || got.AutoApprovePlan {
		t.Errorf("run started with %+v; want the plan's options %+v, approved by a person", got, want)
	}
	if v.State != api.PlanApproved || v.Run.ID != r.ID || v.Run.State != store.RunRunning {
		t.Errorf("plan page after approval: %s, run %d (%s); want approved, run %d running", v.State, v.Run.ID, v.Run.State, r.ID)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "bob"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving again = %v, want a conflict", err)
	}
	if n := len(f.started()); n != 1 {
		t.Errorf("approving twice started %d runs, want one", n)
	}
}

// The project said builders 6 and max_agents 8 when the plan was
// approved, but the plan had kept its options from before, and the run
// kept afm's defaults, 4 and 6. A limit the plan's options leave at zero
// is the project's when the run starts; one given is kept.
func TestApprovingAPlanStartsItsRunWithTheProjectsAgentLimits(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "afm", Options: `{"Builders": 6, "MaxAgents": 8, "QA": 3}`}); err != nil {
		t.Fatal(err)
	}
	o := planRunOptions(t)
	o.ProjectName, o.Builders, o.QA = "afm", 0, 2
	r := plannedWith(t, f.st, o, false)
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts = %+v, want one", starts)
	}
	if got := starts[0]; got.Builders != 6 || got.MaxAgents != 8 || got.QA != 2 {
		t.Errorf("run started with builders %d, max_agents %d, qa %d; want the project's 6 and 8, and the plan's own qa 2",
			got.Builders, got.MaxAgents, got.QA)
	}
}

// The project named make e2e local-only, but a run's options are a
// snapshot from when it was planned or first started. A run started from
// the project, a resume's rerun or a continue included, takes the
// project's local-only checks as they stand now, on top of its own and the
// pack's, each once, so the scheduler meets a criterion naming one by the
// builder's recorded run_check.
func TestARunTakesItsProjectsLocalOnlyChecks(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "afm", Options: `{"CILocalOnly": ["make e2e", "make smoke"]}`}); err != nil {
		t.Fatal(err)
	}
	o := planRunOptions(t)
	o.ProjectName, o.CILocalOnly = "afm", []string{"make smoke"}
	r := plannedWith(t, f.st, o, false)
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts = %+v, want one", starts)
	}
	if want := []string{"make smoke", "make e2e"}; !slices.Equal(starts[0].CILocalOnly, want) {
		t.Fatalf("run started with local-only checks %q, want %q", starts[0].CILocalOnly, want)
	}
	p := pack.Pack{CI: pack.CI{LocalOnly: []string{"make e2e", "make lint-docs"}}}
	if got, want := ciLocalOnly(withPackGate(starts[0], p), p), []string{"make e2e", "make lint-docs", "make smoke"}; !slices.Equal(got, want) {
		t.Errorf("scheduler's local checks = %q, want the pack's then the project's, each once: %q", got, want)
	}
}

// A run started from a project takes the project's named one-test
// commands as they stand now under its own, and the project's repeat cap
// when it sets none, so a command named after the plan reaches the builder.
func TestARunTakesItsProjectsNamedTestCommands(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	opts := `{"TestCommands": {"e2e": "npx playwright test -g {test} {package}", "go": "go test -run {test} {package}"}, "CheckRepeatMax": 40}`
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "afm", Options: opts}); err != nil {
		t.Fatal(err)
	}
	o := planRunOptions(t)
	o.ProjectName, o.TestCommands = "afm", map[string]string{"go": "go test -count 1 -run {test} {package}"}
	r := plannedWith(t, f.st, o, false)
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	starts := f.started()
	if len(starts) != 1 {
		t.Fatalf("starts = %+v, want one", starts)
	}
	want := map[string]string{"e2e": "npx playwright test -g {test} {package}", "go": "go test -count 1 -run {test} {package}"}
	if !maps.Equal(starts[0].TestCommands, want) || starts[0].CheckRepeatMax != 40 {
		t.Fatalf("run started with test commands %q, repeat cap %d; want %q and 40", starts[0].TestCommands, starts[0].CheckRepeatMax, want)
	}
}

// A run that cannot start leaves the plan approved, and its timeline says
// why; afm plan --approve says so too.
func TestARunThatCannotStartSaysWhy(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	f.b.start = func(context.Context, cli.RunOptions) (store.Run, buildFunc, error) {
		return store.Run{}, nil, errors.New("github is down")
	}
	r := plannedWith(t, f.st, planRunOptions(t), false)
	v, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann")
	if err != nil {
		t.Fatal(err)
	}
	last := v.Timeline[len(v.Timeline)-1]
	if v.State != api.PlanApproved || last.Kind != EventPlanStartFailed || !strings.Contains(last.Text, "could not start its run: github is down") {
		t.Errorf("plan page = %s, timeline %+v; want approved, saying why the run did not start", v.State, v.Timeline)
	}
	plannedWith(t, f.st, planRunOptions(t), false)
	_, err = f.b.Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Next", GitHubRepo: "o/r", By: "ann"})
	if err == nil || !strings.Contains(err.Error(), "Approved the plan") || !strings.Contains(err.Error(), "github is down") {
		t.Errorf("afm plan --approve = %v; want it approved but saying the run did not start", err)
	}
}

// A plan made with approve only is approved and left for afm run.
func TestApprovingAnApproveOnlyPlanStartsNothing(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	r := plannedWith(t, f.st, planRunOptions(t), true)
	v, err := f.b.ApprovePlan(context.Background(), api.RunRef(r.ID), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if v.State != api.PlanApproved || v.Run.State != store.RunPlanned {
		t.Errorf("plan page = %s, run %s; want approved, still planned", v.State, v.Run.State)
	}
	if starts := f.started(); len(starts) != 0 {
		t.Errorf("an approve-only plan started %+v", starts)
	}
}

// afm plan --approve starts the run as the UI does, and says so; asking
// again finds no plan waiting and starts none.
func TestPlanApproveStartsItsRunOnce(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	r := plannedWith(t, f.st, planRunOptions(t), false)
	res, err := f.b.Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Next", GitHubRepo: "o/r", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Approved the plan for run") || !strings.Contains(res.Text, "Started run") {
		t.Errorf("afm plan --approve said %q; want it approved and started", res.Text)
	}
	if starts := f.started(); len(starts) != 1 || starts[0].Builders != 3 {
		t.Fatalf("starts = %+v, want one with the plan's options", starts)
	}
	if got, _ := f.st.GetRun(ctx, r.ID); got.State != store.RunRunning {
		t.Errorf("run %d is %s, want running", r.ID, got.State)
	}
	if _, err := f.b.Plan(ctx, cli.PlanOptions{Mode: cli.PlanApprove, Project: "Next", GitHubRepo: "o/r", By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving again = %v, want a refusal", err)
	}
	if n := len(f.started()); n != 1 {
		t.Errorf("approving twice started %d runs, want one", n)
	}
}

// afm run on a run its approval started follows that run, starting no
// other; one for other tickets than the run's plan is still refused.
func TestRunFollowsARunItsApprovalStarted(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	o := planRunOptions(t)
	r := plannedWith(t, f.st, o, false)
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.StartRun(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != r.ID || !got.Following {
		t.Errorf("afm run = run %d, following %v; want run %d followed", got.ID, got.Following, r.ID)
	}
	other := o
	other.Tickets = []string{"DEV-77"}
	if _, err := f.b.StartRun(ctx, other); err == nil {
		t.Error("afm run of other tickets followed the started run")
	}
	if n := len(f.started()); n != 2 {
		t.Errorf("starts = %d, want the approval's and the refused one's", n)
	}
}

// A plan made with run options keeps them, filled in from the plan and
// checked, so approving starts the run afm run would have; without them it
// keeps none and approving starts nothing, as before.
func TestMakingAPlanKeepsHowItsRunStarts(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	var made []cli.PlanOptions
	f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error { made = append(made, o); return nil }
	ro := api.RunOptions{InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done", Base: "main", Remote: "origin",
		Checks: []string{"make test"}, TimeCap: time.Hour, CheckTimeout: time.Hour, Poll: time.Minute, Builders: 3, WeeklyCap: 0.9}
	po := cli.PlanOptions{Mode: cli.PlanMake, Project: "Next", Team: "DEV", GitHubRepo: "o/r", ReadyState: "Todo", Repo: t.TempDir(),
		Base: "dev", UsageMax: 0.7, BuilderAllow: []string{"Bash(npm *)"}, Tickets: []string{"DEV-50"}, Run: &ro, ApproveOnly: true}
	if _, err := f.b.Plan(ctx, po); err != nil {
		t.Fatal(err)
	}
	if len(made) != 1 || made[0].Run == nil {
		t.Fatalf("planned with %+v; want one plan carrying its run options", made)
	}
	got := *made[0].Run
	if got.Project != "Next" || got.Team != "DEV" || got.GitHubRepo != "o/r" || got.Repo != po.Repo || got.ReadyState != "Todo" ||
		got.UsageMax != 0.7 || !slices.Equal(got.BuilderAllow, po.BuilderAllow) || !slices.Equal(got.Tickets, po.Tickets) ||
		got.Base != "dev" || got.Builders != 3 || got.WeeklyCap != 0.9 || !made[0].ApproveOnly {
		t.Errorf("run options = %+v; want the plan's repo, tickets, patterns and usage limit over the given ones", got)
	}
	bad := cli.PlanOptions{Mode: cli.PlanMake, Project: "Next", Team: "DEV", GitHubRepo: "o/r", Repo: t.TempDir(), Run: &api.RunOptions{Builders: -1}}
	if _, err := f.b.Plan(ctx, bad); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("a plan whose run could not start = %v, want it refused before planning", err)
	}
	if len(made) != 1 {
		t.Errorf("a refused plan was made: %+v", made[1:])
	}
}

// Picked tickets of a kept project that names no tracker project, as one
// whose pack has a tracker project per epic, plan for a person to approve
// even when they share no project, and approving the plan starts its run of
// exactly those tickets.
func TestPickedTicketsPlanAndStartWithNoTrackerProject(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	tr := pickedTracker(t)
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
	ctx := context.Background()
	var made []cli.PlanOptions
	f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error { made = append(made, o); return nil }
	ro := api.RunOptions{InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done", Remote: "origin",
		Checks: []string{"make test"}, TimeCap: time.Hour, CheckTimeout: time.Hour, Poll: time.Minute}
	// T-1 is in Billing and T-2 in Ops, so they share no project.
	po := cli.PlanOptions{Mode: cli.PlanMake, Team: "T", GitHubRepo: "o/r", ReadyState: "Todo", Repo: t.TempDir(), UsageMax: 0.7,
		Tickets: []string{"T-1", "T-2"}, Run: &ro}
	if _, err := f.b.Plan(ctx, po); err != nil {
		t.Fatalf("a plan of picked tickets with no tracker project = %v, want it made", err)
	}
	if len(made) != 1 || made[0].Run == nil || made[0].Run.Project != "" || !slices.Equal(made[0].Run.Tickets, po.Tickets) {
		t.Fatalf("planned with %+v; want one plan whose run builds T-1 and T-2", made)
	}
	r := plannedRun(t, f.st, "", plan.Ticket{Key: "T-1"}, plan.Ticket{Key: "T-2"})
	body, err := json.Marshal(made[0].Run)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetPlanStart(ctx, store.PlanStart{RunID: r.ID, Options: string(body)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatal(err)
	}
	if starts := f.started(); len(starts) != 1 || !slices.Equal(starts[0].Tickets, po.Tickets) {
		t.Errorf("starts after approval = %+v, want one run of T-1 and T-2", starts)
	}
	if got, _ := f.st.GetRun(ctx, r.ID); got.State != store.RunRunning {
		t.Errorf("run %d is %s, want running", r.ID, got.State)
	}
}

// A plan sent with no checks, as afm plan sends, gets the repo's own make
// lint and make test, as afm run's do; a repo without them is refused
// before planning.
func TestAPlansRunGetsTheReposChecks(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	ctx := context.Background()
	var made []cli.PlanOptions
	f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error { made = append(made, o); return nil }
	ro := api.RunOptions{InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done", Remote: "origin",
		TimeCap: time.Hour, CheckTimeout: time.Hour, Poll: time.Minute}
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "Makefile"), []byte("lint:\n\tgo vet ./...\ntest:\n\tgo test ./...\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	po := cli.PlanOptions{Mode: cli.PlanMake, Project: "Next", Team: "DEV", GitHubRepo: "o/r", ReadyState: "Todo", Repo: repo, UsageMax: 0.7, Run: &ro}
	if _, err := f.b.Plan(ctx, po); err != nil {
		t.Fatal(err)
	}
	if len(made) != 1 || !slices.Equal(made[0].Run.Checks, []string{"make lint", "make test"}) {
		t.Errorf("planned with %+v; want the repo's make lint and make test", made)
	}
	po.Repo = t.TempDir()
	if _, err := f.b.Plan(ctx, po); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("a plan for a repo with no checks = %v, want it refused", err)
	}
}

// makePlan keeps the run options its plan starts with beside the run, and
// whether approving only approves.
func TestMakePlanKeepsItsRunOptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOpts(t, t.TempDir())
	o.Team, o.Tickets = "T", []string{"T-1", "T-2"}
	o.Run, o.ApproveOnly = &api.RunOptions{Project: "Billing", GitHubRepo: "o/r", Builders: 3}, true
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes")}}
	r, _, err := makePlan(ctx, st, o, planNames{}, pickedTracker(t), rt, io.Discard)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	ps, err := st.PlanStart(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got api.RunOptions
	if err := json.Unmarshal([]byte(ps.Options), &got); err != nil {
		t.Fatal(err)
	}
	if got.Builders != 3 || got.Project != "Billing" || !ps.ApproveOnly {
		t.Errorf("kept %+v, approve only %v; want the plan's run options, approve only", got, ps.ApproveOnly)
	}
}

// A plan approved with --project "" was kept with no project
// name, so its run never took its project's settings, live or on
// continue. A run started from an approved plan whose repo has exactly one
// kept project stores that project's name, as a run started with --use
// does; with none, or two keeping the repo, it stores none.
func TestApprovingAPlanStoresTheRepoKeptProject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		kept map[string]string // project name to the repo it keeps
		want string
	}{
		{name: "one kept project", kept: map[string]string{"afm": "O/R"}, want: "afm"},
		{name: "none kept", kept: map[string]string{"web": "o/web"}},
		{name: "two keep the repo", kept: map[string]string{"afm": "o/r", "afm2": "o/r"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newStartFixture(t)
			ctx := context.Background()
			for name, repo := range tt.kept {
				keepProject(t, f.st, name, cli.RunOptions{GitHubRepo: repo, Builders: 5})
			}
			r := plannedWith(t, f.st, planRunOptions(t), false)
			if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
				t.Fatal(err)
			}
			starts := f.started()
			if len(starts) != 1 || starts[0].ProjectName != tt.want {
				t.Fatalf("starts = %+v, want one with project %q", starts, tt.want)
			}
			if got := keptRunStart(t, f.backendFixture, r.ID).ProjectName; got != tt.want {
				t.Errorf("run_starts keeps project %q, want %q", got, tt.want)
			}
		})
	}
}

// keptRunStart is the options run id's start keeps for a continue.
func keptRunStart(t *testing.T, f *backendFixture, id int64) cli.RunOptions {
	t.Helper()
	rs, err := f.st.RunStart(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var kept cli.RunOptions
	if err := json.Unmarshal([]byte(rs.Options), &kept); err != nil {
		t.Fatal(err)
	}
	return kept
}
