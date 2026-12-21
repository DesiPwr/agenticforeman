package sandbox

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// tryRecorder keeps every step a try reports and every plain check it runs.
type tryRecorder struct {
	mu     sync.Mutex
	steps  []TryStep
	checks []string
	env    []string
	onStep func(TryStep)
}

func (r *tryRecorder) step(s TryStep) {
	r.mu.Lock()
	r.steps = append(r.steps, s)
	on := r.onStep
	r.mu.Unlock()
	if on != nil {
		on(s)
	}
}

// check is a plain check that passes unless its command says fail.
func (r *tryRecorder) check(_ context.Context, dir string, env []string, command string, _ time.Duration) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks = append(r.checks, command)
	r.env = env
	if _, err := os.Stat(dir); err != nil {
		return "no worktree: " + err.Error(), false
	}
	return command + " ok", !strings.Contains(command, "fail")
}

// ended is each finished step as "name status".
func (r *tryRecorder) ended() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.steps {
		if s.Status != TryRunning {
			out = append(out, s.Name+" "+s.Status)
		}
	}
	return out
}

func tryManager(t *testing.T, f fixture, d *fakeDocker) *Manager {
	t.Helper()
	return f.stackManager(t, d, Stack{Files: []string{"compose.yaml"}, SetupService: "app", Setup: []string{"make", "migrate"},
		Runner: &Runner{Image: "golang:1.25"}})
}

func tryOptions(rec *tryRecorder) TryOptions {
	readings := []int64{300 << 20, 700 << 20, 500 << 20}
	var mu sync.Mutex
	return TryOptions{
		StackChecks: []string{"make e2e"}, Checks: []string{"make lint"}, CheckTimeout: time.Minute,
		Check: rec.check, Step: rec.step,
		Memory: func(context.Context, string) (int64, error) {
			mu.Lock()
			defer mu.Unlock()
			v := readings[0]
			if len(readings) > 1 {
				readings = readings[1:]
			}
			return v, nil
		},
		MemoryEvery: time.Millisecond,
	}
}

// assertTornDown checks nothing of the try is left: no worktree, no local
// branch, no project, no compose file.
func assertTornDown(t *testing.T, f fixture, d *fakeDocker, res TryResult) {
	t.Helper()
	if exists(res.Dir) || strings.Contains(git(t, f.operator, "worktree", "list"), res.Dir) {
		t.Errorf("worktree %s still there", res.Dir)
	}
	if b := git(t, f.operator, "branch", "--list", res.Branch); b != "" {
		t.Errorf("local branch %s kept", res.Branch)
	}
	if !slices.Contains(d.commands(), res.Project+" down --volumes --remove-orphans") {
		t.Errorf("project %s never removed: %q", res.Project, d.commands())
	}
	if exists(f.root + "/.compose/" + res.Project + ".json") {
		t.Error("afm's compose file kept")
	}
	if heads := git(t, f.origin, "for-each-ref", "--format=%(refname)", "refs/heads"); heads != "refs/heads/main" {
		t.Errorf("the remote's branches are %q, want main alone", heads)
	}
}

func TestTryPassesRunsEveryStepAndTearsDown(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, ps: func(string) string { return `{"Service":"db","State":"running"}` }}
	rec := &tryRecorder{}
	res := tryManager(t, f, d).Try(context.Background(), "TRY-1", tryOptions(rec))

	if !res.Passed || res.Failed != nil || res.Interrupted {
		t.Fatalf("result = %+v, want a pass", res)
	}
	want := []string{"worktree passed", "stack up passed", "setup passed", "in-stack: make e2e passed", "check: make lint passed", "teardown passed"}
	if got := rec.ended(); !slices.Equal(got, want) {
		t.Errorf("steps = %q, want %q", got, want)
	}
	for _, s := range res.Steps {
		if s.Name == "setup" && s.Took < 0 {
			t.Errorf("setup took %v", s.Took)
		}
	}
	if res.PeakMemory != 700<<20 {
		t.Errorf("peak memory = %d, want the highest reading %d", res.PeakMemory, 700<<20)
	}
	if !slices.Equal(rec.env, []string{"COMPOSE_PROJECT_NAME=" + res.Project}) {
		t.Errorf("plain check env = %q, want the try's project", rec.env)
	}
	assertTornDown(t, f, d, res)
}

func TestTryWithAFailingSetupGivesItsOutputAndLogs(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, setupFail: true, logs: "db-1  | FATAL: role \"app\" does not exist",
		ps: func(string) string {
			return `{"Service":"db","State":"running","Health":"unhealthy"}
{"Service":"app","State":"running","Health":"healthy"}`
		}}
	rec := &tryRecorder{}
	res := tryManager(t, f, d).Try(context.Background(), "TRY-2", tryOptions(rec))

	if res.Passed || res.Failed == nil || res.Failed.Name != "setup" {
		t.Fatalf("failed step = %+v, want setup", res.Failed)
	}
	if !strings.Contains(res.Failed.Output, "setup failed") {
		t.Errorf("failed output = %q, want the setup's error", res.Failed.Output)
	}
	if !strings.Contains(res.Failed.Logs, `role "app" does not exist`) {
		t.Errorf("logs = %q, want the database's", res.Failed.Logs)
	}
	if !slices.Contains(d.commands(), res.Project+" logs --no-color --tail 50 db") {
		t.Errorf("logs not read for the unhealthy service alone: %q", d.commands())
	}
	if len(rec.checks) > 0 || slices.ContainsFunc(rec.ended(), func(s string) bool { return strings.HasPrefix(s, "in-stack") }) {
		t.Errorf("checks ran on a stack whose setup failed: %q", rec.ended())
	}
	assertTornDown(t, f, d, res)
}

func TestTryInterruptedTearsDown(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, checkBlock: true}
	rec := &tryRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec.onStep = func(s TryStep) {
		if strings.HasPrefix(s.Name, "in-stack") && s.Status == TryRunning {
			cancel()
		}
	}
	res := tryManager(t, f, d).Try(ctx, "TRY-3", tryOptions(rec))

	if res.Passed || !res.Interrupted {
		t.Fatalf("result = %+v, want interrupted", res)
	}
	if len(rec.checks) > 0 {
		t.Errorf("plain checks ran after the interrupt: %q", rec.checks)
	}
	if got := rec.ended(); got[len(got)-1] != "teardown passed" {
		t.Errorf("steps = %q, want teardown last", got)
	}
	assertTornDown(t, f, d, res)
}

func TestTryKeptLeavesTheStackAndSaysHowToRemoveIt(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	rec := &tryRecorder{}
	o := tryOptions(rec)
	o.Keep = true
	res := tryManager(t, f, d).Try(context.Background(), "TRY-4", o)

	if !res.Passed || res.Kept == nil {
		t.Fatalf("result = %+v, want a kept pass", res)
	}
	if !exists(res.Dir) {
		t.Error("worktree removed, want it kept")
	}
	if slices.ContainsFunc(d.commands(), func(c string) bool { return strings.Contains(c, " down ") || strings.HasSuffix(c, " stop") }) {
		t.Errorf("the kept stack was stopped: %q", d.commands())
	}
	all := strings.Join(res.Kept.Remove, "\n")
	for _, want := range []string{"down --volumes --remove-orphans", "worktree remove --force " + res.Dir, "branch -D " + res.Branch} {
		if !strings.Contains(all, want) {
			t.Errorf("removal commands %q lack %q", all, want)
		}
	}
	if !strings.Contains(strings.Join(res.Kept.Reach, "\n"), "run --rm afm-check sh") {
		t.Errorf("reach = %q, want how to get into the stack", res.Kept.Reach)
	}
	if slices.Contains(rec.ended(), "teardown passed") {
		t.Error("a kept try was torn down")
	}
}
