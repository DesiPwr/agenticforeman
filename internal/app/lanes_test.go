package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// gitRepo is a clone of GitHub repo ghRepo, whose remote is named remote.
func gitRepo(t *testing.T, ghRepo, remote string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	gitIn(t, dir, "remote", "add", remote, "https://github.com/"+ghRepo+".git")
	return dir
}

func laneStore(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	r, err := st.CreateRun(context.Background(), store.Run{Epic: "P", StartedBy: "n", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	return st, r
}

func apiRun(t *testing.T) cli.RunOptions {
	t.Helper()
	return cli.RunOptions{
		Repo: gitRepo(t, "o/api", "origin"), Worktrees: filepath.Join(t.TempDir(), "wt", "api"), Base: "main", Remote: "origin",
		GitHubRepo: "o/api", Checks: []string{"make test"}, TimeCap: time.Minute, CheckTimeout: time.Minute,
		UsageMax: 0.8, ReviewRounds: 2, ReviewState: "In Review", DoneState: "Done", Store: "/s/afm.db",
	}
}

// A run over two repos builds a lane for the other, with its own
// sandboxes, review gate, base, GitHub client and push and commit checks.
func TestBuildMakesALaneForEachOtherRepo(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	o := apiRun(t)
	web := cli.RunOptions{Repo: gitRepo(t, "o/web", "upstream"), Worktrees: filepath.Join(t.TempDir(), "wt", "web"), Base: "develop", Remote: "upstream",
		GitHubRepo: "o/web", Checks: []string{"npm test"}, TestCommand: "npx jest {package} -t {test}"}
	lin := linear.New(linear.Endpoint, "lin_test", nil)
	approved := plan.Plan{Naming: &plan.Naming{}, RepoNaming: map[string]plan.Naming{"o/web": {Commit: plan.NameRule{Template: "{KEY} {summary}"}}}}
	deps, _, err := buildLogged(o, pack.Default(), lin, st, r.ID, "/bin/afm", []cli.RunOptions{web}, laneShapes(approved, pack.Default().Git),
		github.NewPool(github.Config{}), discard())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if l := deps.Lanes["o/web"]; l.CommitShape != "KEY summary" {
		t.Errorf("o/web's commit shape = %q, want its own repo's", l.CommitShape)
	}
	if len(deps.Lanes) != 1 {
		t.Fatalf("lanes = %v, want one for o/web", deps.Lanes)
	}
	l, ok := deps.Lanes["o/web"]
	if !ok {
		t.Fatalf("no lane for o/web: %v", deps.Lanes)
	}
	if l.Base != "upstream/develop" {
		t.Errorf("o/web's base = %q, want upstream/develop", l.Base)
	}
	if l.Sandboxes == nil || l.Sandboxes == deps.Sandboxes || l.Bases == nil || l.CI == nil || l.Reviews == nil || l.Commits == nil || l.Schema == nil {
		t.Errorf("o/web's lane left a piece out or shares the run's sandboxes: %+v", l)
	}
	if g, ok := l.Gate.(*review.Gate); !ok || g == deps.Gate {
		t.Errorf("o/web's gate = %T, want a review gate of its own", l.Gate)
	}
	if pub, ok := l.Shipper.(*ship.Publisher); !ok || !pub.Checks() || !pub.SkipsUnchanged() || l.Shipper == deps.Shipper {
		t.Errorf("o/web's shipper = %T, want its own publisher with the push check", l.Shipper)
	}
	// Both repos' gates take the run's new settings, and both repos'
	// stalled sandboxes are reclaimed and closed with the run.
	if gates, err := runGates(deps); err != nil || len(gates) != 2 {
		t.Errorf("runGates = %d gates, %v; want both repos'", len(gates), err)
	}
	var closers []func()
	rs, err := runSandboxes(deps, &closers)
	if all, ok := rs.(reclaimers); err != nil || !ok || len(all) != 2 || len(closers) != 2 {
		t.Errorf("runSandboxes = %T with %d closers, %v; want both repos'", rs, len(closers), err)
	}
}

// Each repo's CI is read through the server's shared client for it.
func TestBuildUsesThePoolsClientForEachRepo(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	o := apiRun(t)
	web := cli.RunOptions{Repo: gitRepo(t, "o/web", "origin"), Worktrees: filepath.Join(t.TempDir(), "wt", "web"), Base: "main", Remote: "origin", GitHubRepo: "o/web",
		Checks: []string{"npm test"}}
	pool := github.NewPool(github.Config{})
	deps, _, err := buildLogged(o, pack.Default(), linear.New(linear.Endpoint, "lin_test", nil), st, r.ID, "/bin/afm", []cli.RunOptions{web}, nil,
		pool, discard())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	for _, repo := range []string{"o/api", "o/web"} {
		ci := deps.CI
		if repo == "o/web" {
			ci = deps.Lanes[repo].CI
		}
		shared, _ := pool.Client(repo)
		if got, ok := ci.(*github.Client); !ok || got != shared {
			t.Errorf("%s's CI client = %T %p, want the pool's %p", repo, ci, got, shared)
		}
	}
}

// A run reads its tickets' blockers in other repos from GitHub.
func TestBuildReadsBlockersPullRequests(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	deps, _, err := buildLogged(apiRun(t), pack.Default(), linear.New(linear.Endpoint, "lin_test", nil), st, r.ID, "/bin/afm", nil, nil,
		github.NewPool(github.Config{}), discard())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if deps.BlockerPRs == nil {
		t.Error("the run reads no blocker's pull request on GitHub")
	}
}

// Two repos whose worktrees would go under one root are refused, so equal
// keys never share a folder.
func TestBuildRefusesLanesSharingAWorktreeRoot(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	o := apiRun(t)
	web := cli.RunOptions{Repo: gitRepo(t, "o/web", "origin"), Worktrees: o.Worktrees, Base: "main", Remote: "origin", GitHubRepo: "o/web"}
	lin := linear.New(linear.Endpoint, "lin_test", nil)
	_, _, err := buildLogged(o, pack.Default(), lin, st, r.ID, "/bin/afm", []cli.RunOptions{web}, nil, github.NewPool(github.Config{}), discard())
	if err == nil || !strings.Contains(err.Error(), "worktree") {
		t.Fatalf("build = %v, want the shared worktree root refused", err)
	}
}

// Each ticket's Compose project is unique across a run's repos: the run's
// own repo keeps today's names, another's carries its repo.
func TestComposeProjectsAreUniqueAcrossARunsRepos(t *testing.T) {
	t.Parallel()
	api := laneProject(7, "o/api", "o/api", "DEV-1")
	if api != sandboxProject(7, "DEV-1") {
		t.Errorf("o/api's project = %q, want today's %q", api, sandboxProject(7, "DEV-1"))
	}
	if got := laneProject(7, "o/api", "", "DEV-1"); got != api {
		t.Errorf("a ticket with no repo = %q, want the run's own %q", got, api)
	}
	web := laneProject(7, "o/api", "o/web", "DEV-1")
	other := laneProject(7, "o/api", "x/web", "DEV-1")
	if web == api || web == other || !strings.HasPrefix(web, "afm7-") {
		t.Errorf("projects %q, %q, %q are not unique to their repos", api, web, other)
	}
	if want := sandbox.ProjectName(laneRunName(7, "o/api", "O/Web"), "DEV-1"); web != want {
		t.Errorf("o/web's project = %q, want %q, as its sandboxes name it", web, want)
	}
}

// A repo the plan puts tickets in takes its options from the kept project
// of that repo, the pack's recipe filling its stack, and its worktrees go
// beside the run's own.
func TestLaneOptionsComeFromTheRepoProject(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	webDir := gitRepo(t, "o/web", "origin")
	keepProject(t, st, "web", cli.RunOptions{GitHubRepo: "O/Web", Repo: webDir, Base: "develop", Checks: []string{"npm test"},
		TestCommand: "npx jest {test}"})
	p := pack.Default()
	p.Stacks = []pack.Recipe{{Name: "web", Repo: "o/web", Compose: []string{"compose.yaml"}}}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-1", "o/api"), entryIn("DEV-2", "o/web"), entryIn("DEV-3", "")}}
	lanes, err := laneOptions(context.Background(), st, o, p, approved)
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
	case strings.Join(l.Checks, ",") != "npm test" || l.TestCommand != "npx jest {test}":
		t.Errorf("lane's checks = %v and %q, want its project's", l.Checks, l.TestCommand)
	case strings.Join(l.Compose, ",") != "compose.yaml":
		t.Errorf("lane's compose = %v, want the recipe's", l.Compose)
	case l.Worktrees != filepath.Join(filepath.Dir(o.Worktrees), filepath.Base(webDir)):
		t.Errorf("lane's worktrees = %s, want beside the run's %s", l.Worktrees, o.Worktrees)
	case l.Store != o.Store:
		t.Errorf("lane's store = %s, want the run's", l.Store)
	}
}

// A repo the plan puts tickets in that no kept project builds refuses the
// run, naming the tickets, rather than build them in the wrong repo.
func TestLaneOptionsRefuseARepoWithNoProject(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-2", "o/web")}}
	_, err := laneOptions(context.Background(), st, apiRun(t), pack.Default(), approved)
	if err == nil || !strings.Contains(err.Error(), "o/web") || !strings.Contains(err.Error(), "DEV-2") {
		t.Fatalf("laneOptions = %v, want o/web and DEV-2 named", err)
	}
}

func entryIn(key, repo string) plan.Entry {
	return plan.Entry{Ticket: plan.Ticket{Key: key, Repo: repo}}
}

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

func keepProject(t *testing.T, st *store.Store, name string, o cli.RunOptions) {
	t.Helper()
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(context.Background(), store.Project{Name: name, Options: string(b)}); err != nil {
		t.Fatal(err)
	}
}

// What shipping warns of reaches the operator's inbox, naming the repo and
// the ticket, as a repo without draft pull requests does.
func TestShippingWarningsReachTheOperatorsInbox(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	ctx := context.Background()
	warnOperator(st, r.ID, "o/api", slog.New(slog.DiscardHandler))(ctx, "DEV-5", "this repo has no draft pull requests")
	msgs, err := st.Inbox(ctx, r.ID, operator)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "o/api") || !strings.Contains(msgs[0].Body, "DEV-5") ||
		!strings.Contains(msgs[0].Body, "no draft pull requests") {
		t.Fatalf("operator's inbox = %+v, want the warning naming o/api and DEV-5", msgs)
	}
}
