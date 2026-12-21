package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// withRecipe fills the stack options a run left out from its pack's recipe
// for the run's repo, and returns the recipe, if there is one. A run's own
// option overrides the recipe's; egress is on when either turns it on.
// With no recipe the options are returned as they came.
func withRecipe(o cli.RunOptions, p pack.Pack) (cli.RunOptions, pack.Recipe, bool) {
	r, ok := p.Recipe(o.GitHubRepo)
	if !ok {
		o.BuilderDeny = nil
		return o, pack.Recipe{}, false
	}
	return fillRecipe(o, r), r, true
}

// withDeny gives o the builder_deny of its pack's recipe for its repo, and
// none when no recipe applies: they are the repo's whatever else the run
// was given.
func withDeny(o cli.RunOptions, p pack.Pack) cli.RunOptions {
	r, _ := p.Recipe(o.GitHubRepo)
	o.BuilderDeny = slices.Clone(r.BuilderDeny)
	return o
}

// fillRecipe fills the stack options o left out from r, and gives it r's
// builder_deny, which no run option overrides.
func fillRecipe(o cli.RunOptions, r pack.Recipe) cli.RunOptions {
	o.BuilderDeny = slices.Clone(r.BuilderDeny)
	if len(o.Compose) == 0 {
		o.Compose = slices.Clone(r.Compose)
	}
	if len(o.StackChecks) == 0 {
		o.StackChecks = slices.Clone(r.Checks)
	}
	if len(o.BuilderAllow) == 0 {
		o.BuilderAllow = slices.Clone(r.BuilderAllow)
	}
	if len(o.Prepare) == 0 {
		o.Prepare = slices.Clone(r.Prepare)
	}
	if len(o.StackSetupChecks) == 0 {
		o.StackSetupChecks = slices.Clone(r.SetupChecks)
	}
	o.SetupService = cmp.Or(o.SetupService, r.SetupService)
	o.Setup = cmp.Or(o.Setup, r.Setup)
	o.StackImage = cmp.Or(o.StackImage, r.Image)
	o.StackTestCommand = cmp.Or(o.StackTestCommand, r.TestCommand)
	o.StackEgress = o.StackEgress || r.Egress
	return o
}

// recipeLine says which recipe applies to repo and where it came from, for
// a plan; empty when none does.
func recipeLine(p pack.Pack, repo string) string {
	r, ok := p.Recipe(repo)
	if !ok {
		return ""
	}
	return fmt.Sprintf("Stack recipe: [stacks.%s] from %s applies to %s; a run's own stack options override its fields.\n",
		r.Name, filepath.Join(p.Dir, pack.FileName), r.Repo)
}

// planRecipe says on w which recipe applies to a plan's repo, and gives the
// plan the recipe's builder tools when it names none of its own, as the
// run will have them and must match the plan's.
func planRecipe(o cli.PlanOptions, p pack.Pack, w io.Writer) (cli.PlanOptions, error) {
	r, ok := p.Recipe(o.GitHubRepo)
	if !ok {
		return o, nil
	}
	if len(o.BuilderAllow) == 0 {
		o.BuilderAllow = slices.Clone(r.BuilderAllow)
	}
	if _, err := io.WriteString(w, recipeLine(p, o.GitHubRepo)); err != nil {
		return o, fmt.Errorf("write: %w", err)
	}
	return o, nil
}

// WithRecipe fills a run's options from its pack's recipe before they are
// checked, so a run may override one field of a recipe and still pass, and
// gives a run with no --check its default checks.
func (b *backend) WithRecipe(ctx context.Context, o api.RunOptions) (api.RunOptions, error) {
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return api.RunOptions{}, err
	}
	// Checks the run was not given are filled here or were filled from its
	// project, so a continue reads them again.
	o.ChecksFilled = o.ChecksFilled || len(o.Checks) == 0
	o.StackChecksFilled = o.StackChecksFilled || len(o.StackChecks) == 0
	o, r, ok := withRecipe(o, p)
	if ok {
		b.cfg.Log.Info("stack recipe applies", "recipe", r.Name, "pack", p.Dir, "repo", o.GitHubRepo)
	}
	return withDefaultChecks(o, ok)
}
