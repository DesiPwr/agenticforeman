package app

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A plan holding several repos may put a ticket in any of them.
func TestPlanReposHoldTheOtherRepos(t *testing.T) {
	t.Parallel()
	o := cli.PlanOptions{GitHubRepo: "o/api", OtherRepos: []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}}
	if got := planRepos(o); !slices.Equal(got, []string{"o/api", "o/web"}) {
		t.Fatalf("planRepos = %v, want o/api then o/web", got)
	}
	if got := planRepos(cli.PlanOptions{GitHubRepo: "o/api"}); !slices.Equal(got, []string{"o/api"}) {
		t.Fatalf("one repo: planRepos = %v", got)
	}
}

// A run's own plan, made when it starts, holds the run's other repos.
func TestRunPlanOptionsCarryTheOtherRepos(t *testing.T) {
	t.Parallel()
	o := cli.RunOptions{GitHubRepo: "o/api", OtherRepos: []api.RepoOptions{{GitHubRepo: "o/web", Repo: "/src/web"}}}
	if got := runPlanOptions(o, "ann"); !reflect.DeepEqual(got.OtherRepos, o.OtherRepos) || got.GitHubRepo != "o/api" || got.By != "ann" {
		t.Fatalf("plan options = %+v, want the run's repos", got)
	}
}

// A repo the run names as one of its own, with no kept project, builds
// from the folder given, with the run's checks.
func TestLaneOptionsTakeTheRunsOtherRepo(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	webDir := gitRepo(t, "o/web", "origin")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: webDir, Base: "develop"}}
	o.Compose = []string{"api-compose.yaml"}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-1", "o/api"), entryIn("DEV-2", "o/web")}}
	lanes, err := laneOptions(context.Background(), st, o, pack.Default(), approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	if len(lanes) != 1 {
		t.Fatalf("lanes = %+v, want one for o/web", lanes)
	}
	l := lanes[0]
	switch {
	case l.GitHubRepo != "o/web" || l.Repo != webDir:
		t.Errorf("lane = %s in %s, want o/web in %s", l.GitHubRepo, l.Repo, webDir)
	case l.Base != "develop" || l.Remote != "origin":
		t.Errorf("lane's base = %s/%s, want origin/develop", l.Remote, l.Base)
	case strings.Join(l.Checks, ",") != "make test":
		t.Errorf("lane's checks = %v, want the run's", l.Checks)
	case len(l.Compose) != 0:
		t.Errorf("lane's compose = %v, want none: the run's stack is its own repo's", l.Compose)
	case l.Worktrees != filepath.Join(filepath.Dir(o.Worktrees), filepath.Base(webDir)):
		t.Errorf("lane's worktrees = %s, want beside the run's", l.Worktrees)
	}
}

// A run's other repo sets the folder, base and remote of the kept project
// of that repo, whose checks the lane keeps.
func TestLaneOptionsOtherRepoOverridesTheRepoProject(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	keepProject(t, st, "web", cli.RunOptions{GitHubRepo: "o/web", Repo: "/elsewhere/web", Base: "develop", Remote: "up",
		Checks: []string{"npm test"}})
	webDir := gitRepo(t, "o/web", "fork")
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "O/Web", Repo: webDir, Remote: "fork", Worktrees: "/wt/web"}}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-2", "o/web")}}
	lanes, err := laneOptions(context.Background(), st, o, pack.Default(), approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	l := lanes[0]
	switch {
	case l.Repo != webDir || l.Base != "develop" || l.Remote != "fork" || l.Worktrees != "/wt/web":
		t.Errorf("lane = %s %s/%s %s, want %s fork/develop /wt/web", l.Repo, l.Remote, l.Base, l.Worktrees, webDir)
	case strings.Join(l.Checks, ",") != "npm test":
		t.Errorf("lane's checks = %v, want its project's", l.Checks)
	}
}

// A picked-ticket run holding several repos takes a ticket an intake
// drafted for any of them.
func TestCheckTicketReposAcceptsTheRunsOtherRepos(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	draftedTickets(t, f.st, map[string]string{"ORBIT-2": "core-services", "ORBIT-3": "globex-web"})
	o := cli.RunOptions{GitHubRepo: "acme/core-services", Repo: "/src/core-services", Tickets: []string{"ORBIT-2", "ORBIT-3"},
		OtherRepos: []api.RepoOptions{{GitHubRepo: "acme/globex-web", Repo: "/src/globex-web"}}}
	if err := f.b.checkTicketRepos(context.Background(), o); err != nil {
		t.Fatalf("checkTicketRepos = %v, want both tickets taken", err)
	}
}

// A kept project of two repos reads back with both.
func TestBackendKeepsATwoRepoProject(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	p := checked(t, api.Project{Name: "orbit", Options: api.RunOptions{GitHubRepo: "acme/core-services", Repo: "/src/ss",
		Checks: []string{"make test"}, OtherRepos: []api.RepoOptions{{GitHubRepo: "acme/globex-web", Repo: "/src/web", Base: "develop"}}}})
	if _, err := f.b.CreateProject(ctx, p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	got, err := f.b.Project(ctx, "orbit")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Options.OtherRepos, p.Options.OtherRepos) {
		t.Fatalf("other repos = %+v, want %+v", got.Options.OtherRepos, p.Options.OtherRepos)
	}
	if all := got.Options.AllRepos(); len(all) != 2 || all[0].Repo != "/src/ss" || all[1].Base != "develop" {
		t.Fatalf("all repos = %+v", all)
	}
}

// A run's status, list and report name every repo it holds, and each
// ticket line its own repo.
func TestRunsAndTicketsNameTheirRepos(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SetRunRepos(ctx, f.run.ID, []store.RunRepo{{Repo: "o/r", Dir: "/r"}, {Repo: "o/web", Dir: "/web"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-40", State: "review", PR: 12, Repo: "o/web"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"o/r", "o/web"}
	st, err := f.b.RunStatus(ctx, api.Latest)
	if err != nil || !slices.Equal(st.Run.Repos, want) {
		t.Fatalf("status run repos = %v, %v; want %v", st.Run.Repos, err, want)
	}
	runs, err := f.b.Runs(ctx)
	if err != nil || !slices.Equal(runs[0].Run.Repos, want) {
		t.Fatalf("runs[0] repos = %+v, %v; want %v", runs[0].Run.Repos, err, want)
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil || !slices.Equal(rep.Run.Repos, want) {
		t.Fatalf("report run repos = %v, %v; want %v", rep.Run.Repos, err, want)
	}
	repos := map[string]string{}
	for _, l := range rep.Lines {
		repos[l.Ticket] = l.Repo
	}
	if repos["DEV-40"] != "o/web" || repos["DEV-28"] != "o/r" {
		t.Fatalf("line repos = %v, want DEV-40 in o/web and DEV-28 in o/r", repos)
	}
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-40")
	if err != nil || tk.Repo != "o/web" {
		t.Fatalf("ticket repo = %q, %v; want o/web", tk.Repo, err)
	}
}
