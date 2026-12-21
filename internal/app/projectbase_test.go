package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// cloneOf is a clone of GitHub repo o/r whose origin has branches, the
// first its default.
func cloneOf(t *testing.T, branches ...string) string {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", branches[0])
	addOrigin(t, repo, "o/r", branches...)
	return repo
}

// keepRaw stores project afm with options as given, as a project kept
// before afm required a base was stored, bypassing every check.
func keepRaw(t *testing.T, st *store.Store, o api.RunOptions) {
	t.Helper()
	opts, err := json.Marshal(checked(t, api.Project{Name: "afm", Options: o}).Options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(context.Background(), store.Project{Name: "afm", Pack: "/packs/me", Options: string(opts)}); err != nil {
		t.Fatal(err)
	}
}

// storedBase is the base afm's project holds in the store.
func storedBase(t *testing.T, st *store.Store) string {
	t.Helper()
	sp, err := st.GetProject(context.Background(), "afm")
	if err != nil {
		t.Fatal(err)
	}
	var o api.RunOptions
	if err := json.Unmarshal([]byte(sp.Options), &o); err != nil {
		t.Fatal(err)
	}
	return o.Base
}

// A project kept with no base reads with its repo's default
// branch, takes a change to its local-only checks or its settings, and
// keeps that branch with it.
func TestAProjectKeptWithNoBaseTakesItsReposDefaultBranch(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "master", "dev"), Checks: []string{"make test"}})
	c := apiClient(t, f.b)
	p, err := c.Project(ctx, "afm")
	if err != nil || p.Options.Base != "master" {
		t.Fatalf("Project = base %q, %v; want master, the repo's default branch", p.Options.Base, err)
	}
	if ps, err := c.Projects(ctx); err != nil || len(ps) != 1 || ps[0].Options.Base != "master" {
		t.Fatalf("Projects = %+v, %v; want afm on master", ps, err)
	}
	got, err := c.UpdateProject(ctx, "afm", "ann", map[string]any{"ci_local_only": []string{"make e2e"}})
	if err != nil || got.Options.Base != "master" || !slices.Equal(got.Options.CILocalOnly, []string{"make e2e"}) {
		t.Fatalf("ci_local_only on a project with no base = %+v, %v; want it kept on master", got.Options, err)
	}
	if b := storedBase(t, f.st); b != "master" {
		t.Fatalf("stored base = %q, want master kept with the change", b)
	}
}

// A settings change alone also keeps the filled base.
func TestASettingsChangeKeepsTheFilledBase(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "trunk"), Checks: []string{"make test"}, MaxAgents: 8})
	if _, err := apiClient(t, f.b).SetProjectSettings(ctx, "afm", "ann", map[string]any{"max_agents": 9}); err != nil {
		t.Fatalf("a settings change on a project with no base: %v", err)
	}
	if b := storedBase(t, f.st); b != "trunk" {
		t.Fatalf("stored base = %q, want trunk kept with the change", b)
	}
}

// Base= changes a project's base and its history records it; a
// branch the remote does not have is refused; a stored base reads as is.
func TestUpdateProjectChangesTheBaseToABranchTheRemoteHas(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	keepRaw(t, f.st, api.RunOptions{GitHubRepo: "o/r", Repo: cloneOf(t, "master", "dev"), Base: "dev", Checks: []string{"make test"}})
	c := apiClient(t, f.b)
	if p, err := c.Project(ctx, "afm"); err != nil || p.Options.Base != "dev" {
		t.Fatalf("a stored base reads as %q, %v; want dev, unchanged", p.Options.Base, err)
	}
	got, err := c.UpdateProject(ctx, "afm", "ann", map[string]any{"base": "master"})
	if err != nil || got.Options.Base != "master" {
		t.Fatalf("base=master = %q, %v", got.Options.Base, err)
	}
	h, err := c.ProjectHistory(ctx, "afm")
	want := []api.SettingChange{{Field: "base", From: "dev", To: "master"}}
	if err != nil || len(h) != 1 || !slices.Equal(h[0].Changes, want) {
		t.Fatalf("history = %+v, %v; want %+v", h, err, want)
	}
	_, err = c.UpdateProject(ctx, "afm", "ann", map[string]any{"base": "nope"})
	if fe, ok := api.AsFieldError(err); !ok || fe.Field != "base" || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("an unknown branch: %v, want a refusal naming base and the branch", err)
	}
	if b := storedBase(t, f.st); b != "master" {
		t.Fatalf("stored base after a refusal = %q, want master", b)
	}
}
