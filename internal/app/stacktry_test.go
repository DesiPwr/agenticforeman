package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// tryDocker answers compose config with a one-service stack and records
// every call.
type tryDocker struct {
	mu    sync.Mutex
	calls []string
}

func (d *tryDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, strings.Join(args, " "))
	if slices.Contains(args, "config") {
		return `{"services":{"db":{"image":"postgres","ports":[{"target":5432}]}}}`, nil
	}
	return "", nil
}

func (d *tryDocker) all() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.calls, "\n")
}

// tryClone is an operator's clone of a bare origin with one commit on main.
func tryClone(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(base, "init", "-q", "--bare", "-b", "main", "origin.git")
	run(base, "clone", "-q", "origin.git", "clone")
	clone := filepath.Join(base, "clone")
	run(clone, "commit", "-q", "--allow-empty", "-m", "initial")
	run(clone, "push", "-q", "origin", "main")
	return clone
}

// tryBackend is a backend whose pack has the [stacks.web] recipe for
// acme/web, and whose tries run on d.
func tryBackend(t *testing.T, d *tryDocker) (*backendFixture, string) {
	t.Helper()
	f := newBackendFixture(t)
	dir := recipeFilePack(t, "stacks/web/compose.yaml")
	p, err := pack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.b.cfg.Pack = p
	f.b.cfg.TryDocker = d
	f.b.cfg.TryMemory = func(context.Context, string) (int64, error) { return 256 << 20, nil }
	f.b.cfg.DockerMemory = dockerOf(64 << 30)
	return f, dir
}

func TestTryStackRunsTheNamedRecipeAndTearsDown(t *testing.T) {
	t.Parallel()
	d := &tryDocker{}
	f, dir := tryBackend(t, d)
	clone := tryClone(t)
	var steps []string
	res, err := f.b.TryStack(context.Background(), api.TryOptions{Recipe: "web", Options: api.RunOptions{
		Repo: clone, Worktrees: filepath.Join(t.TempDir(), "wt"), Checks: []string{"test -d .git || test -f .git"},
	}}, func(s api.TryStep) { steps = append(steps, s.Name+" "+s.Status) })
	if err != nil {
		t.Fatalf("TryStack: %v", err)
	}
	if !res.Passed || res.Recipe != "web" || res.PeakMemory != 256<<20 {
		t.Fatalf("result = %+v, want a pass on the web recipe", res)
	}
	for _, want := range []string{"stack up passed", "check: test -d .git || test -f .git passed", "teardown passed"} {
		if !slices.Contains(steps, want) {
			t.Errorf("steps %q lack %q", steps, want)
		}
	}
	if !strings.Contains(d.all(), "-f "+filepath.Join(dir, "stacks", "web", "compose.yaml")) {
		t.Errorf("the recipe's compose file was not used:\n%s", d.all())
	}
	if _, err := os.Stat(res.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree %s left behind: %v", res.Dir, err)
	}
}

func TestTryStackTakesAProjectsRepoAndItsRecipe(t *testing.T) {
	t.Parallel()
	d := &tryDocker{}
	f, _ := tryBackend(t, d)
	clone := tryClone(t)
	p := checked(t, api.Project{Name: "web", Options: api.RunOptions{GitHubRepo: "acme/web", Repo: clone,
		Worktrees: filepath.Join(t.TempDir(), "wt"), CheckTimeout: time.Minute}})
	if _, err := f.b.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	res, err := f.b.TryStack(context.Background(), api.TryOptions{ProjectName: "web"}, func(api.TryStep) {})
	if err != nil || !res.Passed || res.Recipe != "web" {
		t.Fatalf("TryStack = %+v, %v; want a pass on the repo's recipe", res, err)
	}
}

func TestTryStackRefusesWhatCannotStart(t *testing.T) {
	t.Parallel()
	clone := tryClone(t)
	tests := []struct {
		name string
		o    api.TryOptions
		want error
	}{
		{name: "unknown recipe", o: api.TryOptions{Recipe: "nope", Options: api.RunOptions{Repo: clone}}, want: api.ErrInvalid},
		{name: "no stack", o: api.TryOptions{Options: api.RunOptions{Repo: clone}}, want: api.ErrInvalid},
		{name: "unknown project", o: api.TryOptions{ProjectName: "nope"}, want: api.ErrNotFound},
		{name: "in-stack checks with no image", o: api.TryOptions{Options: api.RunOptions{Repo: clone, Compose: []string{"c.yaml"},
			StackChecks: []string{"make e2e"}}}, want: api.ErrInvalid},
		{name: "not a clone", o: api.TryOptions{Recipe: "web", Options: api.RunOptions{Repo: t.TempDir(), Worktrees: t.TempDir()}}, want: api.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &tryDocker{}
			f, _ := tryBackend(t, d)
			called := false
			if _, err := f.b.TryStack(context.Background(), tt.o, func(api.TryStep) { called = true }); !errors.Is(err, tt.want) {
				t.Errorf("TryStack = %v, want %v", err, tt.want)
			}
			if called || d.all() != "" {
				t.Error("a refused try started")
			}
		})
	}
}
