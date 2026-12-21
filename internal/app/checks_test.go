package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// repoWith is a repo directory holding a Makefile of text, or none when
// text is empty.
func repoWith(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if text != "" {
		if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestWithDefaultChecks(t *testing.T) {
	t.Parallel()
	both := "GO ?= go\n\nlint:\n\tgolangci-lint run\n\n.PHONY: test lint\ntest: lint\n\t$(GO) test ./...\n"
	tests := []struct {
		name     string
		makefile string
		o        cli.RunOptions
		recipe   bool
		want     []string
		wantErr  []string // what the refusal names; none means no refusal
		notErr   string   // a check the refusal must not name, as the repo has it
	}{
		{name: "the run's own checks", makefile: "", o: cli.RunOptions{Checks: []string{"npm test"}}, want: []string{"npm test"}},
		{name: "a recipe's checks", o: cli.RunOptions{StackChecks: []string{"go test ./..."}}, recipe: true},
		{name: "both make targets", makefile: both, want: []string{"make lint", "make test"}},
		{name: "a recipe with no checks takes the make targets", makefile: both, recipe: true, want: []string{"make lint", "make test"}},
		{name: "no Makefile", wantErr: []string{"make lint", "make test", "--check"}},
		{name: "no lint target", makefile: "test:\n\tgo test ./...\nlint-fix:\n\ttrue\nLINT := x\n", wantErr: []string{"make lint", "--check"}, notErr: "make test"},
		{name: "no test target", makefile: "lint:\n\ttrue\n", wantErr: []string{"make test"}, notErr: "make lint"},
		{name: "a target in a recipe line is not a target", makefile: "lint:\n\techo test: ok\n", wantErr: []string{"make test"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.o.Repo = repoWith(t, tt.makefile)
			got, err := withDefaultChecks(tt.o, tt.recipe)
			if len(tt.wantErr) > 0 {
				assertRefusal(t, err, tt.wantErr, tt.notErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Checks, tt.want) {
				t.Errorf("checks = %q, want %q", got.Checks, tt.want)
			}
		})
	}
}

// assertRefusal checks err refuses the run, naming each of want and not
// notWant.
func assertRefusal(t *testing.T, err error, want []string, notWant string) {
	t.Helper()
	if err == nil || !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err %q does not name %q", err, w)
		}
	}
	if notWant != "" && strings.Contains(err.Error(), notWant) {
		t.Errorf("err %q names %s, which the Makefile has", err, notWant)
	}
}

// A repo with a recipe in the pack runs the recipe's checks and none of
// afm's own, so a team's repo needs no make targets for afm.
func TestServerRunsARecipeRepoWithTheRecipesChecks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack = recipePack()
	var got cli.RunOptions
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		got = o
		return store.Run{}, nil, errors.New("stop here")
	}
	o := runWithoutChecks("acme/web", repoWith(t, ""))
	if _, err := apiClient(t, f.b).StartRun(context.Background(), o); err == nil || !strings.Contains(err.Error(), "stop here") {
		t.Fatalf("StartRun = %v, want it to reach the start", err)
	}
	if len(got.Checks) != 0 || !slices.Equal(got.StackChecks, webRecipe.Checks) {
		t.Errorf("run started with checks %q and in-stack checks %q; want only the recipe's", got.Checks, got.StackChecks)
	}
}

// A repo with no recipe, no --check and no make targets is refused before
// anything starts, and the refusal names the missing checks.
func TestServerRefusesARunWithNoChecksToRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack = recipePack()
	f.b.start = func(context.Context, cli.RunOptions) (store.Run, buildFunc, error) {
		t.Fatal("a run with no checks started")
		return store.Run{}, nil, nil
	}
	_, err := apiClient(t, f.b).StartRun(context.Background(), runWithoutChecks("acme/api", repoWith(t, "build:\n\tgo build\n")))
	if err == nil || !strings.Contains(err.Error(), "make lint") || !strings.Contains(err.Error(), "make test") {
		t.Fatalf("StartRun = %v, want a refusal naming make lint and make test", err)
	}
}

func runWithoutChecks(repo, dir string) cli.RunOptions {
	return cli.RunOptions{Project: "Epic", Team: "DEV", GitHubRepo: repo, Repo: dir, Builders: 1,
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "main", Remote: "origin", TimeCap: time.Hour, CheckTimeout: time.Minute, UsageMax: 0.8, Poll: time.Minute}
}
