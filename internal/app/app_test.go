package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// run prepares a run as the server does for afm run and afm start; these
// tests are about the refusals that come before any building.
func run(ctx context.Context, o cli.RunOptions, getenv func(string) string, home string) error {
	_, build, err := prepare(ctx, o, pack.Default(), getenv, home)
	if err != nil {
		return err
	}
	return build(ctx)
}

func TestARunOfALinearPackNeedsTheLinearKey(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(string) string { return "" }
	_, _, err := prepare(context.Background(), cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Builders: 1, Version: "v0.1.0"},
		linearPack(), env, home)
	if err == nil || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Fatalf("err = %v, want it to name LINEAR_API_KEY", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".afm")); err == nil {
		t.Error("run made ~/.afm before checking its key")
	}
}

func TestRunRefusesADevBuild(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(string) string { return "lin_key" }
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Builders: 1, Version: "v0.0.0-20261126-abc+dirty"}
	err := run(context.Background(), o, env, home)
	if err == nil || !strings.Contains(err.Error(), "not a tagged release") || !strings.Contains(err.Error(), "self-update") {
		t.Fatalf("err = %v, want a refusal pointing at self-update", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".afm")); err == nil {
		t.Error("run made ~/.afm before refusing the build")
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	o := withDefaults(cli.RunOptions{Repo: repo}, "/home/op")
	if o.Store != "/home/op/.afm/afm.db" {
		t.Errorf("Store = %q", o.Store)
	}
	if want := filepath.Join("/home/op/.afm/worktrees", filepath.Base(repo)); o.Worktrees != want {
		t.Errorf("Worktrees = %q, want %q", o.Worktrees, want)
	}
	kept := withDefaults(cli.RunOptions{Repo: repo, Store: "/s.db", Worktrees: "/wt"}, "/home/op")
	if kept.Store != "/s.db" || kept.Worktrees != "/wt" {
		t.Errorf("explicit paths were replaced: %+v", kept)
	}
}

// checkIdleRunner checks build gave the runner agents run on, so resource
// readings see them, with no turns yet.
func checkIdleRunner(t *testing.T, runner *claudecli.Runner) {
	t.Helper()
	if runner == nil || len(runner.Live()) != 0 {
		t.Errorf("build gave runner %v, want one with no turns yet", runner)
	}
}

// checkCommitRewriter: a push refused for its commit subjects can go back
// to the builder.
func checkCommitRewriter(t *testing.T, deps scheduler.Deps) {
	t.Helper()
	if _, ok := deps.Commits.(*commitcheck.Checker); !ok {
		t.Errorf("commits is %T, want the commit check", deps.Commits)
	}
}

func TestBuildWiresRealPieces(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q", "-b", "main", repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	r, err := st.CreateRun(context.Background(), store.Run{Epic: "P", StartedBy: "n", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	o := cli.RunOptions{
		Repo: repo, Worktrees: filepath.Join(t.TempDir(), "wt"), Base: "main", Remote: "origin",
		GitHubRepo: "o/r", Checks: []string{"true"}, TimeCap: time.Minute, CheckTimeout: time.Minute,
		UsageMax: 0.8, ReviewRounds: 2, ReviewState: "In Review", DoneState: "Done", Store: "/s/afm.db",
	}
	lin := linear.New(linear.Endpoint, "lin_test", nil)
	deps, runner, err := build(o, pack.Default(), lin, st, r.ID, "/bin/afm")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	checkIdleRunner(t, runner)
	if deps.Tracker == nil || deps.Sandboxes == nil || deps.Builder == nil || deps.Gate == nil || deps.Shipper == nil || deps.Store == nil || deps.Surfaces == nil || deps.Bases == nil {
		t.Errorf("build left a piece out: %+v", deps)
	}
	// An architect decides proposed contracts and lease claims during the
	// run, so neither waits for nobody.
	if _, ok := deps.Architect.(*plan.Architect); !ok {
		t.Errorf("architect is %T, want the plan's architect", deps.Architect)
	}
	// The push check is on: a branch touching an unleased surface is not
	// pushed, however its files were written.
	pub, ok := deps.Shipper.(*ship.Publisher)
	if !ok {
		t.Fatalf("shipper is %T, want *ship.Publisher", deps.Shipper)
	}
	if !pub.Checks() {
		t.Error("the publisher runs no push check")
	}
	checkCommitRewriter(t, deps)
	// Builders run through the runtime driver on the hub-aware CLI adapter,
	// which has every capability, so no fallback is in use.
	d, ok := deps.Builder.(*runtime.Driver)
	if !ok {
		t.Fatalf("builder is %T, want the runtime driver", deps.Builder)
	}
	for _, c := range runtime.All() {
		if fb := d.Plan().Fallback(c); fb != "" {
			t.Errorf("fallback %s in use for %s, want the CLI's own", fb, c)
		}
	}

	bad := o
	bad.GitHubRepo = "not-a-repo"
	if _, _, err := build(bad, pack.Default(), lin, st, r.ID, "/bin/afm"); err == nil {
		t.Error("build with a bad GitHub repository succeeded")
	}
	bad = o
	bad.Repo = t.TempDir() // not a git checkout
	if _, _, err := build(bad, pack.Default(), lin, st, r.ID, "/bin/afm"); err == nil {
		t.Error("build outside a git checkout succeeded")
	}
}

func TestBuildersMayCallTheHubsTools(t *testing.T) {
	t.Parallel()
	if b := strings.Join(builderArgs(nil, nil, nil), " "); !strings.Contains(b, "mcp__afm") {
		t.Errorf("builder args do not allow the hub's tools: %s", b)
	}
}

// During a run the architect decides through the hub's tools, and still
// edits nothing.
func TestRunArchitectMayCallTheHubsToolsOnly(t *testing.T) {
	t.Parallel()
	a := strings.Join(runArchitectArgs(), " ")
	if !strings.Contains(a, "mcp__afm") || !strings.Contains(a, "dontAsk") {
		t.Errorf("run architect args do not allow the hub's tools: %s", a)
	}
	if strings.Contains(a, "Edit") || strings.Contains(a, "Write") || strings.Contains(a, "acceptEdits") {
		t.Errorf("run architect args allow edits: %s", a)
	}
}

func TestDefaultsMakeTheStorePathAbsolute(t *testing.T) {
	t.Parallel()
	// Hooks run in the agent's worktree, so a relative store path would
	// point somewhere else there.
	o := withDefaults(cli.RunOptions{Repo: t.TempDir(), Store: "rel/afm.db"}, "/home/op")
	if !filepath.IsAbs(o.Store) {
		t.Errorf("Store = %q, want it absolute", o.Store)
	}
}

func TestAgentArgs(t *testing.T) {
	t.Parallel()
	b := strings.Join(builderArgs(nil, nil, nil), " ")
	for _, want := range []string{"acceptEdits", "Bash(git commit *)", "--disallowedTools", "Bash(git push *)", "Bash(git rebase *)"} {
		if !strings.Contains(b, want) {
			t.Errorf("builder args lack %q: %s", want, b)
		}
	}
	r := strings.Join(reviewerArgs("", nil, false), " ")
	if strings.Contains(r, "Edit") || strings.Contains(r, "Write") || !strings.Contains(r, "dontAsk") {
		t.Errorf("reviewer args are not read-only: %s", r)
	}
	q := strings.Join(qaArgs([]string{"make lint", "make test"}, "go test -run {test} {package}", false), " ")
	if strings.Contains(q, "Edit") || strings.Contains(q, "Write") || !strings.Contains(q, "dontAsk") {
		t.Errorf("QA args let it edit: %s", q)
	}
	// curl can write files (-o) and send any readable file anywhere (-d @f),
	// whatever host a pattern names first.
	if strings.Contains(q, "curl") {
		t.Errorf("QA args allow curl: %s", q)
	}
	for _, want := range []string{"Bash(make lint)", "Bash(make test *)", "Bash(git diff *)", "Bash(go test -run *)"} {
		if !strings.Contains(q, want) {
			t.Errorf("QA args lack %q: %s", want, q)
		}
	}
	if q := strings.Join(qaArgs([]string{"make test"}, "", false), " "); strings.Contains(q, "go test") {
		t.Errorf("QA args allow a test command when none is set: %s", q)
	}
}

func TestSelfUpdateNeedsAbsoluteTarget(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := SelfUpdate(context.Background(), cli.SelfUpdateOptions{Current: "v0.1.0", GitHubRepo: "o/r", Repo: ".", Remote: "origin", To: "bin/afm"}, &out)
	if err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("err = %v, want the relative path refused", err)
	}
}

func TestReportUpdate(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		out  release.Outcome
		want string
	}{
		"newest": {release.Outcome{To: "v0.2.0"}, "afm v0.2.0 is the newest release; nothing to install.\n"},
		"with the UI": {release.Outcome{From: "v0.1.0", To: "v0.2.0", Path: "/x/afm", Installed: true, UI: true},
			"Installed afm v0.2.0 at /x/afm (was v0.1.0), with the web UI. CI passed on its commit.\n"},
		"without the UI": {release.Outcome{From: "v0.1.0", To: "v0.2.0", Path: "/x/afm", Installed: true},
			"Installed afm v0.2.0 at /x/afm (was v0.1.0), without the web UI (--no-ui): afm serve offers the API alone. CI passed on its commit.\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var w bytes.Buffer
			if err := reportUpdate(&w, tt.out); err != nil || w.String() != tt.want {
				t.Errorf("reportUpdate = %q, %v; want %q", w.String(), err, tt.want)
			}
		})
	}
}

func TestStackFrom(t *testing.T) {
	t.Parallel()
	if got := stackFrom(cli.RunOptions{}); got != nil {
		t.Errorf("no compose files gave stack %+v, want none", got)
	}
	got := stackFrom(cli.RunOptions{Compose: []string{"compose.yaml"}, SetupService: "app", Setup: "make migrate && make seed"})
	want := &sandbox.Stack{Files: []string{"compose.yaml"}, SetupService: "app", Setup: []string{"sh", "-c", "make migrate && make seed"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stack = %+v, want %+v", got, want)
	}
	if got := stackFrom(cli.RunOptions{Compose: []string{"c.yaml"}}); got.SetupService != "" || got.Setup != nil {
		t.Errorf("stack with no setup = %+v", got)
	}
}

func TestStackFromInStack(t *testing.T) {
	t.Parallel()
	got := stackFrom(cli.RunOptions{Compose: []string{"compose.yaml"}, StackImage: "golang:1.25", StackEgress: true,
		StackTestCommand: "go test -run {test} {package}", CheckTimeout: time.Minute})
	want := &sandbox.Stack{Files: []string{"compose.yaml"}, Runner: &sandbox.Runner{Image: "golang:1.25", Egress: true},
		TestCommand: "go test -run {test} {package}", CheckTimeout: time.Minute}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stack = %+v, want %+v", got, want)
	}
}

func TestQAMayRunOneTestInTheStackOnlyWhenTheRunHasOne(t *testing.T) {
	t.Parallel()
	if q := strings.Join(qaArgs([]string{"make test"}, "", true), " "); !strings.Contains(q, "mcp__afm__stack_test") {
		t.Errorf("QA args do not allow the in-stack test: %s", q)
	}
	if q := strings.Join(qaArgs([]string{"make test"}, "", false), " "); strings.Contains(q, "stack_test") {
		t.Errorf("QA args allow an in-stack test the run does not have: %s", q)
	}
	if q := strings.Join(qaArgs([]string{"make test"}, "", true), " "); strings.Contains(q, "docker") {
		t.Errorf("QA args allow docker: %s", q)
	}
}

type fakeStackChecker struct {
	key, name, command, by string
	timeout                time.Duration
	rc                     sandbox.CheckRun
}

func (f *fakeStackChecker) StackCheck(_ context.Context, key, name, command, by string, timeout time.Duration) (sandbox.CheckRun, error) {
	f.key, f.name, f.command, f.by, f.timeout = key, name, command, by, timeout
	return f.rc, nil
}

func TestTheGateRunsInStackChecksAsTheGate(t *testing.T) {
	t.Parallel()
	f := &fakeStackChecker{rc: sandbox.CheckRun{Passed: true, Output: "ok"}}
	rc, err := inStack{f}.RunInStack(context.Background(), "DEV-1", "integration", "go test ./...", time.Minute)
	if err != nil || !rc.Passed || rc.Output != "ok" {
		t.Errorf("RunInStack = %+v, %v", rc, err)
	}
	if f.key != "DEV-1" || f.name != "integration" || f.command != "go test ./..." || f.by != "gate" || f.timeout != time.Minute {
		t.Errorf("StackCheck called with %+v", f)
	}
}

func TestStackEventsGoOnTheRunsStream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	recordStack(st, r.ID, nil)(ctx, "DEV-1", sandbox.EventStack, `{"health":"healthy"}`)
	evs, err := st.ListSubjectEvents(ctx, r.ID, "DEV-1", sandbox.EventStack)
	if err != nil || len(evs) != 1 || evs[0].Body != `{"health":"healthy"}` {
		t.Errorf("events = %v, %v; want the stack event", evs, err)
	}
}
