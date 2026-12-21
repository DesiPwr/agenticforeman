package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// tryBackend answers a stack try with res, after reporting its steps.
type tryBackend struct {
	*apiBackend
	res api.TryResult
	got api.TryOptions
}

func (b *tryBackend) TryStack(_ context.Context, o api.TryOptions, step func(api.TryStep)) (api.TryResult, error) {
	b.got = o
	for _, s := range b.res.Steps {
		step(api.TryStep{Name: s.Name, Status: api.StepRunning})
		step(s)
	}
	return b.res, b.record("try")
}

func TestStackTryPrintsEachStepAndThePeak(t *testing.T) {
	b := &tryBackend{apiBackend: &apiBackend{}, res: api.TryResult{Passed: true, Project: "afm-try-1", Recipe: "web", PeakMemory: 512 << 20,
		Steps: []api.TryStep{{Name: "stack up", Status: api.StepPassed, Took: 12300 * time.Millisecond}, {Name: "teardown", Status: api.StepPassed, Took: time.Second}}}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"stack", "try", "--repo", "/src/app", "--recipe", "web", "--base", "dev"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if b.got.Options.Repo != "/src/app" || b.got.Recipe != "web" || b.got.Options.Base != "dev" || b.got.Keep {
		t.Errorf("sent %+v", b.got)
	}
	for _, want := range []string{"stack up", "passed", "12.3s", "teardown", "Peak memory: 512.0 MiB", "The stack passed"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
}

func TestStackTryPrintsItsWarnings(t *testing.T) {
	b := &tryBackend{apiBackend: &apiBackend{}, res: api.TryResult{Passed: true, Warnings: []string{"[stacks.web] needs 9.0 GiB. Raise Docker's memory."}}}
	a, stdout, _ := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"stack", "try", "--repo", "/src/app"}); code != exitOK {
		t.Fatalf("exit %d, want a pass: a warning does not fail the try", code)
	}
	if !strings.Contains(stdout.String(), "Warning: [stacks.web] needs 9.0 GiB. Raise Docker's memory.") {
		t.Errorf("output lacks the warning:\n%s", stdout)
	}
}

func TestStackTryFailureShowsItsOutputAndLogsAndFails(t *testing.T) {
	failed := api.TryStep{Name: "setup", Status: api.StepFailed, Output: "migrate: no such table", Logs: "db-1 | FATAL: boom"}
	b := &tryBackend{apiBackend: &apiBackend{}, res: api.TryResult{Failed: &failed, Steps: []api.TryStep{failed}}}
	a, stdout, _ := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"stack", "try", "--repo", "/src/app"}); code != exitFailed {
		t.Fatalf("exit %d, want a failure", code)
	}
	for _, want := range []string{"migrate: no such table", "Service logs", "db-1 | FATAL: boom", "The stack failed at setup"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
}

func TestStackTryKeptSaysHowToReachAndRemoveIt(t *testing.T) {
	b := &tryBackend{apiBackend: &apiBackend{}, res: api.TryResult{Passed: true,
		Kept: &api.KeptStack{Reach: []string{"db port 5432: localhost:55001"}, Remove: []string{"git -C /src/app worktree remove --force /wt/try-1"}}}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"stack", "try", "--use", "web", "--keep"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if b.got.ProjectName != "web" || b.got.Options.Repo != "" || !b.got.Keep {
		t.Errorf("sent %+v, want the project, no repo of its own, kept", b.got)
	}
	for _, want := range []string{"localhost:55001", "Remove it with", "worktree remove --force /wt/try-1"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
}

func TestStackTryDefaultsToTheCurrentClone(t *testing.T) {
	b := &tryBackend{apiBackend: &apiBackend{}, res: api.TryResult{Passed: true}}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"stack", "try"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !filepath.IsAbs(b.got.Options.Repo) {
		t.Errorf("repo = %q, want the current directory made absolute", b.got.Options.Repo)
	}
}

func TestStackRefusesOtherUses(t *testing.T) {
	for _, args := range [][]string{{"stack"}, {"stack", "up"}, {"stack", "try", "extra"}} {
		a, _, _ := apiApp(t, &tryBackend{apiBackend: &apiBackend{}})
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%q: exit %d, want usage", args, code)
		}
	}
}
