package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// A run's other repo that names its kept project takes that project's
// checks and one-test command in its lane, even with another project of
// the repo kept first; its own checks, when given, win.
func TestALaneTakesTheProjectItsRepoNames(t *testing.T) {
	t.Parallel()
	run := cli.RunOptions{ProjectName: "shop", GitHubRepo: "acme/shop", Checks: []string{"make test"}, TestCommand: "go test -run {test}"}
	kept := keptProjects{
		byRepo: map[string]cli.RunOptions{"acme/web": {GitHubRepo: "acme/web", Repo: "/old", Checks: []string{"old"}, TestCommand: "old {test}"}},
		byName: map[string]cli.RunOptions{
			"aaa-web": {GitHubRepo: "acme/web", Repo: "/old", Checks: []string{"old"}, TestCommand: "old {test}"},
			"web":     {GitHubRepo: "acme/web", Repo: "/src/web", Base: "develop", Checks: []string{"npm test"}, TestCommand: "npx vitest run {test}"},
		},
	}
	for _, tc := range []struct {
		name   string
		other  api.RepoOptions
		checks []string
	}{
		{"the project's checks", api.RepoOptions{GitHubRepo: "acme/web", Repo: "/src/web", Project: "web"}, []string{"npm test"}},
		{"its own checks", api.RepoOptions{GitHubRepo: "acme/web", Repo: "/src/web", Project: "web", Checks: []string{"npm run lint"}}, []string{"npm run lint"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lo, err := laneBase(run, "acme/web", []string{"SHOP-2"}, kept, map[string]api.RepoOptions{"acme/web": tc.other})
			if err != nil {
				t.Fatal(err)
			}
			if lo.Repo != "/src/web" || lo.Base != "develop" || lo.TestCommand != "npx vitest run {test}" || !slices.Equal(lo.Checks, tc.checks) {
				t.Errorf("lane = repo %q, base %q, test %q, checks %q; want web's, checks %q", lo.Repo, lo.Base, lo.TestCommand, lo.Checks, tc.checks)
			}
		})
	}
	// A repo of the run's own cross-repo project takes the run's one-test
	// command and the checks the project keeps for that repo.
	same := map[string]api.RepoOptions{"acme/web": {GitHubRepo: "acme/web", Repo: "/src/web", Project: "shop", Checks: []string{"npm test"}}}
	lo, err := laneBase(run, "acme/web", []string{"SHOP-2"}, kept, same)
	if err != nil || lo.Repo != "/src/web" || lo.TestCommand != run.TestCommand || !slices.Equal(lo.Checks, []string{"npm test"}) {
		t.Errorf("a repo of the run's own project: lane repo %q, test %q, checks %q, %v; want the run's test, the repo's checks",
			lo.Repo, lo.TestCommand, lo.Checks, err)
	}
	gone := map[string]api.RepoOptions{"acme/web": {GitHubRepo: "acme/web", Repo: "/src/web", Project: "removed"}}
	if _, err := laneBase(run, "acme/web", []string{"SHOP-2"}, kept, gone); !errors.Is(err, ErrRefused) {
		t.Errorf("a lane naming a project no longer kept = %v, want it refused", err)
	}
}
