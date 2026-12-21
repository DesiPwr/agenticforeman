package cli

import (
	"context"
	"slices"
	"testing"
)

// afm plan --check gives the run's own repo its checks, recorded with the
// plan as afm start and afm run give them, so a repo with no recipe and no
// Makefile targets can be planned.
func TestPlanCommandTakesChecks(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r", "--check", "terraform validate", "--check", "tflint"}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.Run == nil || !slices.Equal(b.plan.Run.Checks, []string{"terraform validate", "tflint"}) {
		t.Fatalf("plan's run options = %+v, want the checks given", b.plan.Run)
	}
}

// With a kept project, --check replaces the project's checks.
func TestPlanCommandChecksOverAKeptProject(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	if code := app.Run(context.Background(), []string{"plan", "--use", "afm", "--project", "P", "--check", "go vet ./..."}); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if b.plan.Run == nil || !slices.Equal(b.plan.Run.Checks, []string{"go vet ./..."}) || !slices.Contains(b.plan.RunGiven, "Checks") {
		t.Fatalf("plan's run options = %+v given %q, want the check given over the project's", b.plan.Run, b.plan.RunGiven)
	}
}

// --with-repo takes the held repo's own checks, as check=, repeated.
func TestWithRepoTakesChecks(t *testing.T) {
	b := &apiBackend{}
	app, _, stderr := planApp(t, b)
	args := []string{"plan", "--project", "P", "--team", "T", "--github-repo", "o/r",
		"--with-repo", "o/gitops=/src/gitops,check=make lint,base=main,check=kubeconform -strict ."}
	if code := app.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr())
	}
	if len(b.plan.OtherRepos) != 1 || !slices.Equal(b.plan.OtherRepos[0].Checks, []string{"make lint", "kubeconform -strict ."}) ||
		b.plan.OtherRepos[0].Base != "main" {
		t.Fatalf("plan's other repos = %+v, want o/gitops with its two checks", b.plan.OtherRepos)
	}
}
