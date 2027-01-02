package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// tryRun names a try's Compose projects, as a run's number names a run's.
const tryRun = "afm"

// TryStack brings up a repo's ticket stack as a run would, from a kept
// project, the pack's recipe or the options given, runs its setup and
// checks, and tears it down. It builds the stack with the same code a run
// does, so a try that passes means a run's stacks will start. It pushes
// nothing and opens no tracker.
func (b *backend) TryStack(ctx context.Context, t api.TryOptions, step func(api.TryStep)) (api.TryResult, error) {
	o, recipe, err := b.tryOptions(ctx, t)
	if err != nil {
		return api.TryResult{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return api.TryResult{}, fmt.Errorf("find home directory: %w", err)
	}
	o = withDefaults(o, home)
	o.Remote = cmp.Or(o.Remote, "origin")
	if o.Base, err = sandbox.ResolveBase(ctx, o.Repo, o.Remote, o.Base); err != nil {
		return api.TryResult{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	m, err := sandbox.New(sandbox.Config{
		Repo: o.Repo, Root: o.Worktrees, Base: o.Base, Remote: o.Remote, Run: tryRun, Stack: stackFrom(o),
		Docker: b.cfg.TryDocker, Log: b.cfg.Log,
	})
	if err != nil {
		return api.TryResult{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	defer m.Close()
	key := fmt.Sprintf("TRY-%d", b.now().UnixMilli())
	b.cfg.Log.Info("stack try", "repo", o.Repo, "base", o.Base, "recipe", recipe.Name, "key", key, "keep", t.Keep)
	res := m.Try(ctx, key, sandbox.TryOptions{
		StackChecks: o.StackChecks, Checks: o.Checks, CheckTimeout: o.CheckTimeout, Keep: t.Keep,
		Check: review.RunCheck, Memory: b.tryMemory(),
		Step: func(s sandbox.TryStep) { step(api.TryStep(s)) },
	})
	b.cfg.Log.Info("stack try ended", "key", key, "passed", res.Passed, "interrupted", res.Interrupted)
	out := tryResult(res, recipe.Name)
	// The peak is kept for the repo, so a run of it plans for what its
	// stack really takes; a try with no recipe and no repo has none.
	recipe.Repo = cmp.Or(o.GitHubRepo, recipe.Repo)
	recordPeak(ctx, b.st, recipe.Repo, key, res.PeakMemory, b.cfg.Log.Warn)
	out.Warnings = b.stackRoom().warnings(ctx, []pack.Recipe{recipe}, res.PeakMemory)
	return out, nil
}

// stackRoom reads Docker's memory as the backend's stand-in says, or with
// the docker CLI, and the peaks kept in the store.
func (b *backend) stackRoom() stackRoom {
	room := storeRoom(b.st)
	if b.cfg.DockerMemory != nil {
		room.Docker = b.cfg.DockerMemory
	}
	return room
}

// tryOptions are the run options a try brings its stack up with: a kept
// project's, under any given, then the named recipe's or the repo's, for
// those still left out. A try with no stack, or one no run could start, is
// refused.
func (b *backend) tryOptions(ctx context.Context, t api.TryOptions) (cli.RunOptions, pack.Recipe, error) {
	o := t.Options
	if t.ProjectName != "" {
		p, err := b.Project(ctx, t.ProjectName)
		if err != nil {
			return o, pack.Recipe{}, err
		}
		o = overProject(o, p)
	}
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return o, pack.Recipe{}, err
	}
	var r pack.Recipe
	if t.Recipe != "" {
		i := slices.IndexFunc(p.Stacks, func(r pack.Recipe) bool { return r.Name == t.Recipe })
		if i < 0 {
			return o, pack.Recipe{}, fmt.Errorf("the pack has no recipe [stacks.%s]: %w", t.Recipe, api.ErrInvalid)
		}
		r = p.Stacks[i]
		o = fillRecipe(o, r)
	} else {
		o, r, _ = withRecipe(o, p)
	}
	if err := checkTry(o); err != nil {
		return o, pack.Recipe{}, fmt.Errorf("%w: %w", err, api.ErrInvalid)
	}
	return o, r, nil
}

// overProject is a project's options with the repo, base and stack options
// the try gives in their place.
func overProject(o cli.RunOptions, p api.Project) cli.RunOptions {
	out := p.Options
	out.Pack = cmp.Or(o.Pack, p.Pack)
	out.Repo, out.Base, out.Remote = cmp.Or(o.Repo, out.Repo), cmp.Or(o.Base, out.Base), cmp.Or(o.Remote, out.Remote)
	out.Worktrees, out.GitHubRepo = cmp.Or(o.Worktrees, out.Worktrees), cmp.Or(o.GitHubRepo, out.GitHubRepo)
	out.SetupService, out.Setup = cmp.Or(o.SetupService, out.SetupService), cmp.Or(o.Setup, out.Setup)
	out.StackImage, out.CheckTimeout = cmp.Or(o.StackImage, out.StackImage), cmp.Or(o.CheckTimeout, out.CheckTimeout)
	for _, l := range []struct{ dst, src *[]string }{{&out.Compose, &o.Compose}, {&out.StackChecks, &o.StackChecks}, {&out.Checks, &o.Checks}} {
		if len(*l.src) > 0 {
			*l.dst = *l.src
		}
	}
	out.StackEgress = out.StackEgress || o.StackEgress
	return out
}

// checkTry refuses a try with no stack, or whose stack no run could start.
func checkTry(o cli.RunOptions) error {
	switch {
	case o.Repo == "":
		return errors.New("a try needs the repo's clone")
	case len(o.Compose) == 0:
		return errors.New("no stack to try: name the pack's recipe, keep one for the repo's GitHub repo, or give its compose files")
	case o.Setup != "" && o.SetupService == "":
		return errors.New("the setup needs a setup service to run in")
	case len(o.StackChecks) > 0 && o.StackImage == "":
		return errors.New("in-stack checks need a stack image to run in")
	}
	return nil
}

// tryMemory reads a try's stack memory as the run's resource readings do,
// or as the backend's stand-in says.
func (b *backend) tryMemory() func(ctx context.Context, project string) (int64, error) {
	if b.cfg.TryMemory != nil {
		return b.cfg.TryMemory
	}
	return func(ctx context.Context, project string) (int64, error) {
		use, err := resources.Docker{}.Stacks(ctx, []string{project})
		if err != nil {
			return 0, fmt.Errorf("read stack memory: %w", err)
		}
		return use[project].MemoryBytes, nil
	}
}

func tryResult(r sandbox.TryResult, recipe string) api.TryResult {
	out := api.TryResult{Passed: r.Passed, Interrupted: r.Interrupted, Dir: r.Dir, Branch: r.Branch, Project: r.Project,
		Recipe: recipe, PeakMemory: r.PeakMemory, Steps: make([]api.TryStep, len(r.Steps))}
	for i, s := range r.Steps {
		out.Steps[i] = api.TryStep(s)
	}
	if r.Failed != nil {
		f := api.TryStep(*r.Failed)
		out.Failed = &f
	}
	if r.Kept != nil {
		out.Kept = &api.KeptStack{Reach: r.Kept.Reach, Remove: r.Kept.Remove}
	}
	return out
}
