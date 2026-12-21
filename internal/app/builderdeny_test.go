package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/linear"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// denyPack has a recipe for each of o/api and o/web, each refusing its
// builders their own commands, and none for o/docs.
func denyPack() pack.Pack {
	p := pack.Default()
	p.Stacks = []pack.Recipe{
		{Name: "api", Repo: "o/api", Compose: []string{"api.yaml"}, BuilderDeny: []string{"Bash(make plan*)", "Bash(make apply*)"}},
		{Name: "web", Repo: "o/web", Compose: []string{"web.yaml"}, BuilderDeny: []string{"Bash(aws *)"}},
	}
	return p
}

// disallowed are the patterns args give --disallowedTools; none when it is
// not given.
func disallowed(args []string) []string {
	i := slices.Index(args, "--disallowedTools")
	if i < 0 || i+1 >= len(args) {
		return nil
	}
	return strings.Split(args[i+1], ",")
}

// A recipe's builder_deny reaches its own repo's builders and QA, as
// disallowed tools no allowed pattern overrides, and never another repo's,
// a repo held with --with-repo included.
func TestRecipeBuilderDenyReachesOnlyItsReposAgents(t *testing.T) {
	t.Parallel()
	st, _ := laneStore(t)
	p := denyPack()
	o, _, _ := withRecipe(apiRun(t), p)
	own := gateConfig(o, nil, nil, 0, nil)
	runArgs := builderArgs(o.BuilderAllow, o.BuilderTools, o.BuilderDeny)
	apiDeny, webDeny := []string{"Bash(make plan*)", "Bash(make apply*)"}, []string{"Bash(aws *)"}
	assertDenied(t, "o/api", map[string][]string{"builder": own.BuilderArgs, "QA": own.QAArgs, "run's builder": runArgs}, apiDeny, webDeny)
	if !slices.Contains(disallowed(own.BuilderArgs), "Bash(git push *)") {
		t.Errorf("builder args %q lost afm's own refused commands", own.BuilderArgs)
	}
	o.OtherRepos = []api.RepoOptions{{GitHubRepo: "o/web", Repo: gitRepo(t, "o/web", "origin"), Base: "main"},
		{GitHubRepo: "o/docs", Repo: gitRepo(t, "o/docs", "origin"), Base: "main"}}
	approved := plan.Plan{Tickets: []plan.Entry{entryIn("DEV-1", "o/api"), entryIn("DEV-2", "o/web"), entryIn("DEV-3", "o/docs")}}
	lanes, err := laneOptions(context.Background(), st, o, p, approved)
	if err != nil {
		t.Fatalf("laneOptions: %v", err)
	}
	if len(lanes) != 2 {
		t.Fatalf("lanes = %d, want o/docs and o/web", len(lanes))
	}
	docs, web := gateConfig(lanes[0], nil, nil, 0, nil), gateConfig(lanes[1], nil, nil, 0, nil)
	assertDenied(t, "o/web", map[string][]string{"builder": web.BuilderArgs, "QA": web.QAArgs}, webDeny, apiDeny)
	assertDenied(t, "o/docs", map[string][]string{"builder": docs.BuilderArgs, "QA": docs.QAArgs}, nil, slices.Concat(apiDeny, webDeny))
}

// A held repo's lane gives the scheduler its own builder args, which every
// builder turn of its tickets reads (first, resumed, CI fix and rework),
// with its recipe's builder_deny and not the run's own repo's.
func TestHeldReposLaneGivesItsBuildersItsOwnDeny(t *testing.T) {
	t.Parallel()
	st, r := laneStore(t)
	p := denyPack()
	o, _, _ := withRecipe(apiRun(t), p)
	o.Compose = nil
	web := cli.RunOptions{Repo: gitRepo(t, "o/web", "origin"), Worktrees: filepath.Join(t.TempDir(), "wt", "web"), Base: "main", Remote: "origin",
		GitHubRepo: "o/web", Checks: []string{"make lint"}, BuilderDeny: []string{"Bash(aws *)"}}
	lin := linear.New(linear.Endpoint, "lin_test", nil)
	deps, _, err := buildLogged(o, p, lin, st, r.ID, "/bin/afm", []cli.RunOptions{web}, laneShapes(plan.Plan{}, p.Git),
		github.NewPool(github.Config{}), discard())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	assertDenied(t, "o/web", map[string][]string{"lane builder": deps.Lanes["o/web"].BuilderArgs},
		[]string{"Bash(aws *)", "Bash(git push *)"}, []string{"Bash(make plan*)"})
}

// assertDenied fails unless each of repo's agents' args refuse every
// pattern of want and none of not.
func assertDenied(t *testing.T, repo string, agents map[string][]string, want, not []string) {
	t.Helper()
	for name, args := range agents {
		got := disallowed(args)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("%s's %s is refused %q, want %s refused", repo, name, got, w)
			}
		}
		for _, n := range not {
			if slices.Contains(got, n) {
				t.Errorf("%s's %s is refused %s, another repo's", repo, name, n)
			}
		}
	}
}

// afm plan --show lists each of the plan's repos' builder_deny.
func TestPlanShowListsTheBuilderDeny(t *testing.T) {
	t.Parallel()
	got := denyText(denyPack(), []string{"o/api", "O/Web", "o/docs"})
	for _, want := range []string{"o/api: Bash(make plan*), Bash(make apply*)", "O/Web: Bash(aws *)"} {
		if !strings.Contains(got, want) {
			t.Errorf("deny text %q, want %q", got, want)
		}
	}
	if strings.Contains(got, "o/docs") {
		t.Errorf("deny text %q names o/docs, which has no recipe", got)
	}
	if denyText(pack.Default(), []string{"o/api"}) != "" {
		t.Error("a pack with no recipes shows a deny line")
	}
}
