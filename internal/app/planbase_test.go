package app

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// addOrigin gives repo an origin remote of GitHub repo ghRepo, a bare repo
// at a path ending in it, with one commit on each of branches, the first
// its default branch, as GitHub has it.
func addOrigin(t *testing.T, repo, ghRepo string, branches ...string) {
	t.Helper()
	root := t.TempDir()
	origin, seed := filepath.Join(root, ghRepo+".git"), filepath.Join(root, "seed")
	gitIn(t, root, "init", "-q", "--bare", "-b", branches[0], origin)
	gitIn(t, root, "init", "-q", "-b", branches[0], seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "initial")
	for _, b := range branches {
		gitIn(t, seed, "push", "-q", origin, "HEAD:refs/heads/"+b)
	}
	gitIn(t, repo, "remote", "add", "origin", origin)
}

func oneTicket() *fakeLister {
	return &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API"}}}}
}

// A repo whose default branch is master is planned on master with no
// --base, and the plan records it.
func TestMakePlanRecordsTheReposDefaultBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "master", "dev")
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	var out bytes.Buffer
	r, p, err := makePlan(ctx, st, o, planNames{}, oneTicket(), rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if p.Base != "master" {
		t.Errorf("plan base = %q, want master", p.Base)
	}
	if saved := loadPlan(t, st, r.ID); saved.Base != "master" {
		t.Errorf("saved plan base = %q, want master", saved.Base)
	}
	if !strings.Contains(out.String(), "Base: o/r master") {
		t.Errorf("plan does not show its base:\n%s", out.String())
	}
}

// A --base the repo does not have fails the plan before any run is
// recorded or agent runs, naming the branches it has.
func TestMakePlanRefusesAMissingBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "master", "dev")
	o.Base = "main"
	_, _, err := makePlan(ctx, st, o, planNames{}, oneTicket(), mustNotRun{t}, &bytes.Buffer{})
	if !errors.Is(err, ErrRefused) || !errors.Is(err, sandbox.ErrNoBase) {
		t.Fatalf("err = %v, want a refusal for a missing base", err)
	}
	for _, w := range []string{"o/r", `"main"`, "master", "dev"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err %q does not name %s", err, w)
		}
	}
	if runs, err := st.AllRuns(ctx); err != nil || len(runs) != 0 {
		t.Errorf("runs = %+v, %v; want none recorded", runs, err)
	}
}

// Each repo of a run takes its own default branch.
func TestMakePlanRecordsEachReposBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "main")
	web := t.TempDir()
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "master")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web}}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API", Description: "Repo: o/r"}}}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, `{"surfaces": [{"name": "pages", "paths": ["src/**"]}], "reason": "r"}`,
		relReply("produces")}}
	_, p, err := makePlan(ctx, st, o, planNames{}, tr, rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if p.Base != "main" || p.RepoBases["o/web"] != "master" {
		t.Errorf("bases = %q, %v; want main and o/web on master", p.Base, p.RepoBases)
	}
}

// planOptsOn is planOpts with an origin whose branches are branches, the
// first the default.
func planOptsOn(t *testing.T, repo string, branches ...string) cli.PlanOptions {
	t.Helper()
	gitIn(t, repo, "init", "-q")
	addOrigin(t, repo, "o/r", branches...)
	gitIn(t, repo, "add", "-A")
	return cli.PlanOptions{Mode: cli.PlanMake, Project: "Billing", Team: "BILL", GitHubRepo: "o/r", ReadyState: "Todo", Repo: repo, By: "naresh", Version: "v0.2.0"}
}

func loadPlan(t *testing.T, st *store.Store, runID int64) plan.Plan {
	t.Helper()
	sp, err := st.GetPlan(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := plan.Load(sp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A repo whose default branch is master runs on master with no --base: the
// run takes the base its approved plan recorded, and cuts worktrees off it.
func TestARunBuildsOnThePlansBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	po := planOptsOn(t, t.TempDir(), "master", "dev")
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}
	_, approved, err := makePlan(ctx, st, po, planNames{}, oneTicket(), rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	o := cli.RunOptions{GitHubRepo: "o/r", Repo: po.Repo, Remote: "origin"}
	got, err := withPlanBase(ctx, o, approved)
	if err != nil {
		t.Fatalf("withPlanBase: %v", err)
	}
	if got.Base != "master" {
		t.Errorf("run base = %q, want master", got.Base)
	}
	gitIn(t, po.Repo, "fetch", "-q", "origin")
	m, err := sandbox.New(sandbox.Config{Repo: got.Repo, Root: t.TempDir(), Base: got.Base, Remote: got.Remote})
	if err != nil {
		t.Fatalf("sandbox: %v", err)
	}
	if _, err := m.Create(ctx, "BILL-12", "Invoice API"); err != nil {
		t.Errorf("a ticket's worktree off origin/master: %v", err)
	}
}

func TestWithPlanBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	addOrigin(t, repo, "o/r", "master", "dev")
	tests := []struct {
		name, given, planned, want string
		refused                    bool
	}{
		{name: "the plan's base", planned: "dev", want: "dev"},
		{name: "the same base given", given: "dev", planned: "dev", want: "dev"},
		{name: "another base given is refused", given: "main", planned: "dev", refused: true},
		{name: "a plan saved before bases takes the default", want: "master"},
		{name: "a plan saved before bases takes the one given", given: "dev", want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := cli.RunOptions{GitHubRepo: "o/r", Repo: repo, Remote: "origin", Base: tt.given}
			got, err := withPlanBase(ctx, o, plan.Plan{Base: tt.planned})
			if tt.refused {
				if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tt.given) || !strings.Contains(err.Error(), tt.planned) {
					t.Fatalf("err = %v, want a refusal naming %s and %s", err, tt.given, tt.planned)
				}
				return
			}
			if err != nil || got.Base != tt.want {
				t.Fatalf("base = %q, %v; want %s", got.Base, err, tt.want)
			}
		})
	}
}

// Another repo's base comes from its saved project when --with-repo gives
// none, at plan time as at run time, so a run of the plan starts on it.
func TestPlanAndRunTakeAnOtherReposProjectBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "main")
	web := t.TempDir()
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "master", "develop")
	keepProject(t, st, "web", cli.RunOptions{GitHubRepo: "o/web", Repo: web, Base: "develop", Checks: []string{"npm test"}})
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web}}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "WEB-1", Title: "Page", Description: "Repo: o/web"}}}}
	// Only o/web has tickets, so only its surfaces are asked for.
	rt := &scriptedRunner{replies: []string{`{"surfaces": [{"name": "pages", "paths": ["src/**"]}], "reason": "r"}`,
		`{"choices": {"surface:pages": "produces", "size": "S"}, "builds_on": [], "reason": "r"}`}}
	_, approved, err := makePlan(ctx, st, o, planNames{}, tr, rt, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if approved.RepoBases["o/web"] != "develop" {
		t.Fatalf("plan's o/web base = %q, want its project's develop", approved.RepoBases["o/web"])
	}
	run := apiRun(t)
	run.GitHubRepo, run.Repo, run.OtherRepos = "o/r", o.Repo, o.OtherRepos
	lanes, err := laneOptions(ctx, st, run, pack.Default(), approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	if len(lanes) != 1 || lanes[0].Base != "develop" {
		t.Fatalf("lanes = %+v, want o/web on develop (plan tickets %+v, held %+v)", lanes, approved.Tickets, approved.HeldTickets)
	}
}

// A saved project base the repo lacks, such as main stored by the old
// default, fails the plan naming the repo's branches, not every run.
func TestMakePlanRefusesAnOtherReposMissingProjectBase(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	o := planOptsOn(t, t.TempDir(), "main")
	web := t.TempDir()
	gitIn(t, web, "init", "-q")
	addOrigin(t, web, "o/web", "master")
	keepProject(t, st, "old-web", cli.RunOptions{GitHubRepo: "o/web", Repo: web, Base: "main"})
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: web}}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "WEB-1", Title: "Page", Description: "Repo: o/web"}}}}
	_, _, err := makePlan(context.Background(), st, o, planNames{}, tr, mustNotRun{t}, &bytes.Buffer{})
	if !errors.Is(err, sandbox.ErrNoBase) || !strings.Contains(err.Error(), "o/web") || !strings.Contains(err.Error(), "master") {
		t.Fatalf("err = %v, want o/web's missing base refused, naming master", err)
	}
}

// Each other repo builds on the base the plan recorded for it.
func TestLanesBuildOnThePlansBases(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	webDir := gitRepo(t, "o/web", "origin")
	keepProject(t, st, "web", cli.RunOptions{GitHubRepo: "o/web", Repo: webDir, Checks: []string{"npm test"}})
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-2", "o/web")}, RepoBases: map[string]string{"O/Web": "master"}}
	lanes, err := laneOptions(context.Background(), st, o, pack.Default(), approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	if len(lanes) != 1 || lanes[0].Base != "master" {
		t.Fatalf("lanes = %+v, want o/web on master", lanes)
	}
}
