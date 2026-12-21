package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// withCurrentChecks is the options of run id, about to continue, with the
// checks and in-stack checks its project and pack give now in place of
// those filled in when it started, so a check changed in either and loaded
// by a restart reaches a run already under way. Checks given with
// the run are kept. A change is recorded once on the run, naming the checks
// removed and added. Checks that cannot be read again are kept as they
// were, and why is logged: the run still continues.
func (b *backend) withCurrentChecks(ctx context.Context, id int64, o cli.RunOptions) cli.RunOptions {
	now, err := b.currentChecks(ctx, o)
	if err != nil {
		b.cfg.Log.Error("read the run's checks again; it continues with those it had", "run", id, "err", err)
		return o
	}
	ch := checksChange(o, now)
	if len(ch.Removed) == 0 && len(ch.Added) == 0 {
		return now
	}
	body, err := json.Marshal(ch)
	if err == nil {
		err = b.event(ctx, id, api.EventChecksChanged, "run", string(body))
	}
	if err != nil {
		b.cfg.Log.Error("record the run's changed checks", "run", id, "err", err)
	}
	b.cfg.Log.Info("a continued run's checks changed", "run", id, "removed", ch.Removed, "added", ch.Added)
	return now
}

// withCurrentCheckTimeout is o, about to continue run id, with its
// project's check timeout as it is now, so a change made while the run was
// stopped, or before a restart, reaches its checks. A timeout the
// run was given is kept, as is one a project that cannot be read or gives
// none would replace.
func (b *backend) withCurrentCheckTimeout(ctx context.Context, id int64, o cli.RunOptions) cli.RunOptions {
	if o.ProjectName == "" || o.CheckTimeoutGiven {
		return o
	}
	p, err := b.Project(ctx, o.ProjectName)
	if err != nil {
		b.cfg.Log.Error("read the run's check timeout again; it continues with the one it had", "run", id, "err", err)
		return o
	}
	if d := p.Options.CheckTimeout; d > 0 && d != o.CheckTimeout {
		b.cfg.Log.Info("a continued run's check timeout changed", "run", id, "from", o.CheckTimeout, "to", d)
		o.CheckTimeout = d
	}
	return o
}

// currentChecks is o with its filled checks read again: the project's, then
// for in-stack checks the pack recipe's, then for checks the repo's make
// targets, as a start fills them (see WithProject and WithRecipe).
func (b *backend) currentChecks(ctx context.Context, o cli.RunOptions) (cli.RunOptions, error) {
	if !o.ChecksFilled && !o.StackChecksFilled {
		return o, nil
	}
	now := o
	if o.ChecksFilled {
		now.Checks = nil
	}
	if o.StackChecksFilled {
		now.StackChecks = nil
	}
	if o.ProjectName != "" {
		p, err := b.Project(ctx, o.ProjectName)
		if err != nil {
			return o, fmt.Errorf("read project %s: %w", o.ProjectName, err)
		}
		if o.ChecksFilled {
			now.Checks = projectChecks(p, o.GitHubRepo)
		}
		if o.StackChecksFilled {
			now.StackChecks = slices.Clone(p.Options.StackChecks)
		}
	}
	pk, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return o, err
	}
	r, recipe := pk.Recipe(o.GitHubRepo)
	if recipe {
		now = recipeStackChecks(now, r, o.StackChecksFilled)
	}
	if !o.ChecksFilled {
		return now, nil
	}
	return withDefaultChecks(now, recipe)
}

// recipeStackChecks is o with recipe r's in-stack checks where it has none,
// and r's setup checks when its in-stack checks were filled.
func recipeStackChecks(o cli.RunOptions, r pack.Recipe, filled bool) cli.RunOptions {
	if len(o.StackChecks) == 0 {
		o.StackChecks = slices.Clone(r.Checks)
	}
	if filled {
		o.StackSetupChecks = slices.Clone(r.SetupChecks)
	}
	return o
}

// projectChecks are the checks project p gives repo, its own or another of
// its repos: those the repo is kept with, else the project's own, as
// ownRepoOptions gives them at a start. p.Repos is not read: it is filled
// only when a project is sent.
func projectChecks(p api.Project, repo string) []string {
	for _, r := range p.Options.AllRepos() {
		if strings.EqualFold(r.GitHubRepo, repo) && len(r.Checks) > 0 {
			return slices.Clone(r.Checks)
		}
	}
	return slices.Clone(p.Options.Checks)
}

// checksChange names the checks was runs that now does not, and those now
// runs that was did not, as the gate names them.
func checksChange(was, now cli.RunOptions) api.ChecksChanged {
	before, after := gateCheckNames(was), gateCheckNames(now)
	var ch api.ChecksChanged
	for _, c := range before {
		if !slices.Contains(after, c) {
			ch.Removed = append(ch.Removed, c)
		}
	}
	for _, c := range after {
		if !slices.Contains(before, c) {
			ch.Added = append(ch.Added, c)
		}
	}
	return ch
}

// gateCheckNames are o's checks, then its in-stack checks, by the names the
// gate gives them (see gateConfig).
func gateCheckNames(o cli.RunOptions) []string {
	names := slices.Clone(o.Checks)
	for _, c := range o.StackChecks {
		names = append(names, "in-stack: "+c)
	}
	return names
}
