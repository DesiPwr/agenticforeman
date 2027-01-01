package app

import (
	"context"
	"maps"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// remotedRepo is a repo whose origin is a bare repo, both in t's temp dir.
func remotedRepo(t *testing.T) (dir, remote string) {
	t.Helper()
	root := t.TempDir()
	dir, remote = filepath.Join(root, "repo"), filepath.Join(root, "remote.git")
	for _, args := range [][]string{{"init", "-q", "--bare", remote}, {"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", remote}} {
		if out, err := exec.CommandContext(context.Background(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir, remote
}

// A run the server starts gets the server's worker machines as its
// scheduler.Deps.Workers, so each online worker approved for the run's
// repo adds its approved slots to how many build at once (with the
// conductor's 6 builders, 2 and 3 more make 11). One offline, or approved
// for another repo, adds none.
func TestARunOnAServerBuildsOnItsWorkers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	b := newBackend(st, backendConfig{})
	for _, m := range []store.Machine{
		{Name: "ann-mbp", State: store.MachineOnline, SlotsAllowed: 2, ReposAllowed: []string{"acme/web"}},
		{Name: "bo-mini", State: store.MachineOnline, SlotsAllowed: 3, ReposAllowed: []string{"acme/web"}},
		{Name: "cy-air", State: store.MachineOffline, SlotsAllowed: 4, ReposAllowed: []string{"acme/web"}},
		{Name: "dee-pro", State: store.MachineOnline, SlotsAllowed: 5, ReposAllowed: []string{"acme/api"}},
	} {
		if _, err := st.CreateMachine(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ := remotedRepo(t)
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: dir, Remote: "origin", Base: "main"}
	w := runWorkersOf(ctx, b.runWorkers, o, nil, pack.Default(), nil, 7, nil)
	if w == nil {
		t.Fatal("a run on a server has no Workers; want the server's worker machines")
	}
	slots, err := w.Slots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"ann-mbp": 2, "bo-mini": 3}; !maps.Equal(slots, want) {
		t.Errorf("Slots = %v; want %v", slots, want)
	}
	// A run outside a server, as afm run alone starts, has no workers.
	if w := runWorkersOf(ctx, nil, o, nil, pack.Default(), nil, 7, nil); w != nil {
		t.Errorf("a run outside a server has Workers %v; want none", w)
	}
}

// A worker build's pull request is titled as the conductor titles
// its own, from the change: with a title shape "{type}({scope}): {KEY}
// {summary}" a change under orbit/ is "feat(orbit): ...", not the key's
// project. A kept pull request's title fits when it is in the shape and is
// not the one afm gives without the change; its commits are held to the
// repo's commit template.
func TestAWorkerRunTitlesFromTheChange(t *testing.T) {
	dir, _ := remotedRepo(t)
	p := pack.Default()
	p.Git.Title, p.Git.Commit = "{type}({scope}): {KEY} {summary}", "{type}({scope}): {summary} ({KEY})"
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: dir, Remote: "origin", Base: "main"}
	r, err := workerRun(context.Background(), o, p, 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk := tracker.Ticket{Key: "XY-5049", Title: "ORBIT LookUp"}
	ch := naming.Change{Commits: []string{"feat(orbit): look up the parcel (XY-5049)"}, Files: []string{"orbit/lookup.go"}}
	if got, err := r.Title(tk, ch); err != nil || got != "feat(orbit): XY-5049 ORBIT LookUp" {
		t.Errorf("title = %q, %v; want %q", got, err, "feat(orbit): XY-5049 ORBIT LookUp")
	}
	for title, want := range map[string]bool{
		"feat(xy): XY-5049 ORBIT LookUp":    false, // afm's title without the change
		"XY-5049: ORBIT LookUp":             false, // out of the shape
		"feat(orbit): XY-5049 ORBIT LookUp": true,
		"fix(api): XY-5049 ORBIT LookUp":    true, // a person's, in the shape
	} {
		if got := r.TitleFits(tk, title); got != want {
			t.Errorf("TitleFits(%q) = %v; want %v", title, got, want)
		}
	}
	if r.CommitTemplate != p.Git.Commit {
		t.Errorf("commit template = %q; want the pack's %q", r.CommitTemplate, p.Git.Commit)
	}
}

// A worker build is granted what the conductor's own build would use: the
// remote's address (the worker has no checkout of the conductor's), the
// base, the pack's branch and title shapes, a builder brief naming its
// branch and commit shape, the run's checks with the local-only ones
// marked, and its review's rounds, check timeout and connectors.
func TestAWorkerRunCarriesTheRunsSettings(t *testing.T) {
	dir, remote := remotedRepo(t)
	p := pack.Default()
	p.Git.Branch, p.Git.Commit = "feature/{key}", "type(scope): {key} summary"
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: dir, Remote: "origin", Base: "main",
		Checks: []string{"make lint", "make test"}, CILocalOnly: []string{"make e2e"},
		ReviewRounds: 3, CheckTimeout: 20 * time.Minute, GateSkill: "review", GateTools: []string{"mcp__jira__get", "Bash(go test *)"},
		TestCommand: "go test -run {test} {package}", BuilderTools: []string{"mcp__linear__get_issue", "Read"}}
	r, err := workerRun(context.Background(), o, p, 7, []string{"jira"})
	if err != nil {
		t.Fatal(err)
	}
	tk := tracker.Ticket{Key: "DEV-9", Title: "Show the widgets"}
	if r.ID != 7 || r.Repo != "acme/web" || r.Remote != remote || r.Base != "main" {
		t.Errorf("run = %d %s %s %s; want 7 acme/web %s main", r.ID, r.Repo, r.Remote, r.Base, remote)
	}
	if got := r.Branch(tk); got != "feature/dev-9" && got != "feature/DEV-9" {
		t.Errorf("branch = %q; want the pack's shape", got)
	}
	if got, err := r.Title(tk, naming.Change{}); err != nil || !strings.Contains(got, "DEV-9") {
		t.Errorf("title = %q, %v; want it to name the ticket", got, err)
	}
	if brief := r.Brief(tk); !strings.Contains(brief, r.Branch(tk)) || !strings.Contains(brief, p.Git.CommitShape()) {
		t.Errorf("brief = %q; want its branch and commit shape", brief)
	}
	checkWorkerChecks(t, r)
	if r.Unchanged == nil {
		t.Error("a worker run reads no pushed branch for having no file changed")
	}
	if r.CommitShape != p.Git.CommitShape() || r.Stack != nil {
		t.Errorf("commit shape %q, stack %+v; want the pack's shape and no stack", r.CommitShape, r.Stack)
	}
	// The worker's agents' hooks hold them as the conductor's are held, and
	// its builders find the servers of the pack's builder_tools by name.
	want := workerproto.HookSpec{TestCommand: "go test -run {test} {package}", GateCommands: []string{"go test *"},
		BuilderConnectors: []string{"linear"}}
	if !reflect.DeepEqual(r.Hooks, want) {
		t.Errorf("hooks = %+v; want %+v", r.Hooks, want)
	}
}

// checkWorkerChecks checks r carries make lint and make test, then the
// local-only make e2e, and a gate of 3 rounds, 20 minutes and jira.
func checkWorkerChecks(t *testing.T, r conductor.Run) {
	t.Helper()
	var names []string
	for _, c := range r.Checks {
		names = append(names, c.Name)
		if c.Command != c.Name || c.Local != (c.Name == "make e2e") {
			t.Errorf("check %+v; want its command as its name, local only for make e2e", c)
		}
	}
	if strings.Join(names, ",") != "make lint,make test,make e2e" {
		t.Errorf("checks = %v; want the run's, then its local-only ones", names)
	}
	if r.Gate.MaxRounds != 3 || r.Gate.CheckTimeout != 20*time.Minute || strings.Join(r.ReviewConnectors, ",") != "jira" {
		t.Errorf("gate = %+v, connectors %v; want 3 rounds, 20m, jira", r.Gate, r.ReviewConnectors)
	}
}

// A repo with a Compose stack sends it with each grant, its files named
// from the repo's root so the worker finds them in its own worktree, with
// its setup, check runner, one-test command and in-stack checks. A Compose
// file outside the repo cannot reach a worker, so such a run builds on the
// conductor alone.
func TestAWorkerRunCarriesTheRunsStack(t *testing.T) {
	dir, _ := remotedRepo(t)
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: dir, Remote: "origin", Base: "main",
		Compose: []string{filepath.Join(dir, "deploy", "compose.yml"), "compose.test.yml"}, SetupService: "app", Setup: "make migrate",
		StackImage: "afm-runner:1", StackEgress: true, StackTestCommand: "go test -run {test} {package}", StackChecks: []string{"make seed", "make itest"},
		StackSetupChecks: []string{"make seed"}}
	r, err := workerRun(context.Background(), o, pack.Default(), 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &workerproto.StackSpec{Files: []string{filepath.Join("deploy", "compose.yml"), "compose.test.yml"}, SetupService: "app",
		Setup: []string{"sh", "-c", "make migrate"}, RunnerImage: "afm-runner:1", RunnerEgress: true,
		TestCommand: "go test -run {test} {package}", Checks: []string{"make seed", "make itest"}, SetupChecks: []string{"make seed"}}
	if !reflect.DeepEqual(r.Stack, want) {
		t.Errorf("stack = %+v; want %+v", r.Stack, want)
	}
	o.Compose = []string{filepath.Join(t.TempDir(), "compose.yml")}
	if _, err := workerRun(context.Background(), o, pack.Default(), 7, nil); err == nil || !strings.Contains(err.Error(), "outside the repo") {
		t.Errorf("workerRun with a Compose file outside the repo: %v; want it refused", err)
	}
}

// committedPack is a pack folder in its own git repo with one commit, and
// that commit, its version.
func committedPack(t *testing.T) (dir, version string) {
	t.Helper()
	dir = t.TempDir()
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "pack"}} {
		if out, err := exec.CommandContext(context.Background(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	out, err := exec.CommandContext(context.Background(), "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return dir, strings.TrimSpace(string(out))
}

// A stack whose Compose file is in the run's pack, as a pack that
// must not change its repos keeps it, offers the run's tickets to workers:
// the file goes named from the pack's root and marked so, with the pack's
// version, beside the repo's own files named from the repo's root. A file
// outside both still keeps the run on the conductor.
func TestAStackInThePackOffersTheRunsTicketsToWorkers(t *testing.T) {
	dir, _ := remotedRepo(t)
	packDir, version := committedPack(t)
	p := pack.Default()
	p.Dir = packDir
	o := cli.RunOptions{GitHubRepo: "acme/web", Repo: dir, Remote: "origin", Base: "main", StackImage: "afm-runner-web:1",
		Compose: []string{filepath.Join(packDir, "stacks", "web", "compose.yaml"), "compose.test.yml"}}
	var got conductor.Run
	hook := func(r conductor.Run) scheduler.Workers { got = r; return fakeRunWorkers{} }
	if w := runWorkersOf(context.Background(), hook, o, nil, p, nil, 7, nil); w == nil {
		t.Fatal("runWorkersOf = nil; want the run offered to workers")
	}
	want := &workerproto.StackSpec{Files: []string{filepath.Join("stacks", "web", "compose.yaml"), "compose.test.yml"},
		InPack: []bool{true, false}, PackVersion: version, RunnerImage: "afm-runner-web:1"}
	if !reflect.DeepEqual(got.Stack, want) {
		t.Errorf("stack = %+v; want %+v", got.Stack, want)
	}
	o.Compose = []string{filepath.Join(t.TempDir(), "compose.yml")}
	_, err := workerRun(context.Background(), o, p, 7, nil)
	if err == nil || !strings.Contains(err.Error(), "outside the repo") {
		t.Errorf("workerRun with a Compose file outside the repo and the pack: %v; want it refused as today", err)
	}
}

// fakeRunWorkers stands in for the desk a run's hook gives.
type fakeRunWorkers struct{ scheduler.Workers }
