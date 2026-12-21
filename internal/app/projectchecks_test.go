package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// afm project set <name> check=... replaces a kept project's checks
// through the API, and afm project remove removes it, so a name can be
// kept again with other options.
func TestBackendSetsAProjectsChecksAndRemovesIt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "argo", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/argo", Repo: "/r", Base: "main", Checks: []string{"make test"}}})); err != nil {
		t.Fatal(err)
	}
	c := apiClient(t, f.b)
	got, err := c.UpdateProject(ctx, "argo", "ann", map[string]any{"checks": []string{"make lint", "kubeconform ."}})
	if err != nil || !slices.Equal(got.Options.Checks, []string{"make lint", "kubeconform ."}) {
		t.Fatalf("UpdateProject = %+v, %v; want the new checks", got.Options.Checks, err)
	}
	if err := c.DeleteProject(ctx, "argo", "ann"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := f.b.Project(ctx, "argo"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("Project after removal: %v, want not found", err)
	}
	if err := c.DeleteProject(ctx, "argo", "ann"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("removing it again: %v, want not found", err)
	}
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "argo", Pack: "/packs/me",
		Options: api.RunOptions{GitHubRepo: "o/argo", Repo: "/r", Checks: []string{"make lint"}}})); err != nil {
		t.Fatalf("keeping the name again: %v", err)
	}
}

// A repo held with --with-repo and check= is checked with those checks on
// its tickets, even when the run's own checks are only in-stack ones a
// held repo cannot run.
func TestHeldReposChecksRunOnItsTickets(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	o.Checks, o.StackChecks, o.Compose = nil, []string{"pytest -m integration"}, []string{"compose.yaml"}
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/gitops", Repo: gitRepo(t, "o/gitops", "origin"), Base: "main", Checks: []string{"make lint"}}}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-2", "o/gitops")}}
	lanes, err := laneOptions(context.Background(), st, o, denyPack(), approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	cfg := gateConfig(lanes[0], nil, nil, 0, nil)
	if len(cfg.Checks) != 1 || cfg.Checks[0].Command != "make lint" {
		t.Fatalf("o/gitops's gate checks = %+v, want its check=", cfg.Checks)
	}
}

// A held repo with no checks of its own, whose run's checks are only
// in-stack ones, is refused before the run starts, and the refusal names
// every way to give it checks.
func TestAHeldRepoWithNoChecksNamesTheWaysToGiveThem(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	o := apiRun(t)
	o.Checks, o.StackChecks, o.Compose = nil, []string{"pytest -m integration"}, []string{"compose.yaml"}
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/gitops", Repo: gitRepo(t, "o/gitops", "origin"), Base: "main"}}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-2", "o/gitops")}}
	_, err := laneOptions(context.Background(), st, o, denyPack(), approved)
	if err == nil {
		t.Fatal("laneOptions: a repo with no checks was given a lane")
	}
	for _, want := range []string{"o/gitops", "check=", "afm project set", "[stacks.", "--check"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

// The run's own repo with no checks names afm plan's --check, --with-repo's
// check= and afm project set among the ways to give them.
func TestNoChecksErrorNamesTheNewWays(t *testing.T) {
	t.Parallel()
	_, err := withDefaultChecks(apiRunNoChecks(t), false)
	if err == nil {
		t.Fatal("a repo with no checks passed")
	}
	for _, want := range []string{"--check", "afm plan", "check=", "afm project set", "[stacks."} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func apiRunNoChecks(t *testing.T) api.RunOptions {
	t.Helper()
	o := apiRun(t)
	o.Checks = nil
	return o
}
