package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var webRecipe = pack.Recipe{
	Name: "web", Repo: "acme/web", Compose: []string{"/packs/acme/stacks/web/compose.yaml"},
	SetupService: "app", Setup: "make migrate", Image: "golang:1.25", Checks: []string{"go test -tags integration ./..."},
	TestCommand: "go test -run {test} {package}", Egress: true, BuilderAllow: []string{"Bash(make *)"},
	Prepare: []string{"make fetch-drivers"},
}

func recipePack() pack.Pack {
	p := pack.Default()
	p.Dir = "/packs/acme"
	p.Stacks = []pack.Recipe{webRecipe}
	return p
}

func TestWithRecipe(t *testing.T) {
	t.Parallel()
	filled := cli.RunOptions{
		GitHubRepo: "acme/web", Compose: webRecipe.Compose, SetupService: "app", Setup: "make migrate",
		StackImage: "golang:1.25", StackChecks: webRecipe.Checks, StackTestCommand: webRecipe.TestCommand,
		StackEgress: true, BuilderAllow: webRecipe.BuilderAllow, Prepare: webRecipe.Prepare,
	}
	ownStack := cli.RunOptions{
		GitHubRepo: "acme/web", Compose: []string{"compose.yaml"}, StackImage: "golang:1.26",
		StackChecks: []string{"make e2e"}, BuilderAllow: []string{"Bash(npm *)"}, Prepare: []string{"./fetch.sh"},
	}
	ownStackFilled := ownStack
	ownStackFilled.SetupService, ownStackFilled.Setup = "app", "make migrate"
	ownStackFilled.StackTestCommand, ownStackFilled.StackEgress = webRecipe.TestCommand, true
	tests := []struct {
		name       string
		o          cli.RunOptions
		p          pack.Pack
		want       cli.RunOptions
		wantRecipe bool
	}{
		{name: "no pack", o: cli.RunOptions{GitHubRepo: "acme/web", Compose: []string{"compose.yaml"}}, p: pack.Default(),
			want: cli.RunOptions{GitHubRepo: "acme/web", Compose: []string{"compose.yaml"}}},
		{name: "no recipe for the repo", o: cli.RunOptions{GitHubRepo: "acme/api"}, p: recipePack(),
			want: cli.RunOptions{GitHubRepo: "acme/api"}},
		{name: "the recipe fills a run with no stack", o: cli.RunOptions{GitHubRepo: "acme/web"}, p: recipePack(),
			want: filled, wantRecipe: true},
		{name: "the run's own options override", o: ownStack, p: recipePack(), want: ownStackFilled, wantRecipe: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, r, ok := withRecipe(tt.o, tt.p)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("options =\n%+v\nwant\n%+v", got, tt.want)
			}
			if ok != tt.wantRecipe || (ok && r.Name != "web") {
				t.Errorf("recipe = %+v, %v; want one: %v", r, ok, tt.wantRecipe)
			}
		})
	}
}

// The recipe's slices are the pack's; a run that changes its own must not
// change the next run's recipe.
func TestWithRecipeCopiesThePacksLists(t *testing.T) {
	t.Parallel()
	p := recipePack()
	o, _, _ := withRecipe(cli.RunOptions{GitHubRepo: "acme/web"}, p)
	o.Compose[0], o.StackChecks[0], o.BuilderAllow[0], o.Prepare[0] = "x", "x", "x", "x"
	if !reflect.DeepEqual(p.Stacks[0], webRecipe) {
		t.Errorf("a run changed the pack's recipe: %+v", p.Stacks[0])
	}
}

// A run sent to the server takes its repo's recipe, with its own in-stack
// checks overriding the recipe's, and passes the option checks only because
// the recipe gives the image those checks run in.
func TestServerStartsARunWithItsRepoRecipe(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack = recipePack()
	var got cli.RunOptions
	f.b.start = func(_ context.Context, o cli.RunOptions) (store.Run, buildFunc, error) {
		got = o
		return store.Run{}, nil, errors.New("stop here")
	}
	o := cli.RunOptions{Project: "Epic", Team: "DEV", GitHubRepo: "acme/web", Repo: "/repo", Builders: 1,
		ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done",
		Base: "main", Remote: "origin", TimeCap: time.Hour, CheckTimeout: time.Minute, UsageMax: 0.8, Poll: time.Minute,
		Checks: []string{"make test"}, StackChecks: []string{"make e2e"}}
	if _, err := apiClient(t, f.b).StartRun(context.Background(), o); err == nil || !strings.Contains(err.Error(), "stop here") {
		t.Fatalf("StartRun = %v, want it to reach the start", err)
	}
	if got.StackImage != webRecipe.Image || !slices.Equal(got.Compose, webRecipe.Compose) || !slices.Equal(got.StackChecks, []string{"make e2e"}) {
		t.Errorf("run started with image %q, compose %q, checks %q; want the recipe's image and files and the run's checks",
			got.StackImage, got.Compose, got.StackChecks)
	}
}

// A plan says which recipe applies and takes its builder tools, which the
// plan records and the run must match.
func TestPlanTakesTheRecipe(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	o, err := planRecipe(cli.PlanOptions{GitHubRepo: "acme/web"}, recipePack(), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(o.BuilderAllow, webRecipe.BuilderAllow) || !strings.Contains(out.String(), "[stacks.web]") {
		t.Errorf("plan options %+v, said %q; want the recipe's tools and its name", o, out.String())
	}
	out.Reset()
	o, _ = planRecipe(cli.PlanOptions{GitHubRepo: "acme/web", BuilderAllow: []string{"Bash(npm *)"}}, recipePack(), &out)
	if !slices.Equal(o.BuilderAllow, []string{"Bash(npm *)"}) {
		t.Errorf("plan tools %q, want the plan's own", o.BuilderAllow)
	}
	out.Reset()
	o, _ = planRecipe(cli.PlanOptions{GitHubRepo: "acme/api"}, recipePack(), &out)
	if len(o.BuilderAllow) != 0 || out.Len() != 0 {
		t.Errorf("with no recipe, plan options %+v, said %q; want them unchanged and nothing said", o, out.String())
	}
}

func TestRecipeLine(t *testing.T) {
	t.Parallel()
	if got := recipeLine(pack.Default(), "acme/web"); got != "" {
		t.Errorf("recipeLine with no recipe = %q, want none", got)
	}
	got := recipeLine(recipePack(), "acme/web")
	for _, want := range []string{"[stacks.web]", "/packs/acme/pack.toml", "acme/web"} {
		if !strings.Contains(got, want) {
			t.Errorf("recipeLine = %q, want it to name %s", got, want)
		}
	}
}
