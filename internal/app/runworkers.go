package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// runWorkersHook gives a run its worker builds: the server's desk for that
// run. A run started outside a server has none.
type runWorkersHook func(conductor.Run) scheduler.Workers

// runWorkers is the server's desk building run r's tickets on its worker
// machines.
func (b *backend) runWorkers(r conductor.Run) scheduler.Workers { return b.desk().ForRun(r) }

// runWorkersOf is the Workers of run runID with options o: each
// online worker approved for its repo adds its approved slots to how many
// build at once. None without hook, when the run's remote cannot be read,
// which a worker needs to clone and push, or when its stack cannot reach a
// worker; the run then builds on the conductor alone, as before.
func runWorkersOf(ctx context.Context, hook runWorkersHook, o cli.RunOptions, lanes []cli.RunOptions, p pack.Pack,
	named func(string) naming.Shapes, runID int64, log *slog.Logger) scheduler.Workers {
	if hook == nil {
		return nil
	}
	r, err := workerRun(ctx, o, p, runID, gateConnectors(o))
	if err != nil {
		if log != nil {
			log.Warn("this run builds on the conductor alone", "err", err)
		}
		return nil
	}
	r.Others = workerLanes(ctx, o, lanes, p, named, runID, log)
	return hook(r)
}

// gateConnectors are the connectors the review of o's repo needs.
func gateConnectors(o cli.RunOptions) []string {
	if o.GateSkill == "" {
		return nil
	}
	return pack.ToolServers(o.GateTools)
}

// workerLanes are the worker builds of the run's other repos, each with its
// own remote, base, checks, stack and naming, as its lane on the conductor
// has them. One that cannot be given to a worker says why, and the
// conductor builds its tickets.
func workerLanes(ctx context.Context, o cli.RunOptions, lanes []cli.RunOptions, p pack.Pack, named func(string) naming.Shapes,
	runID int64, log *slog.Logger) map[string]conductor.Run {
	out := map[string]conductor.Run{}
	for _, lo := range lanes {
		lo = withRunSettings(o, lo)
		lp := p
		lp.Git = named(lo.GitHubRepo)
		r, err := workerRun(ctx, lo, lp, runID, gateConnectors(lo))
		if err != nil {
			if log != nil {
				log.Warn("this repo's tickets build on the conductor alone", "repo", lo.GitHubRepo, "err", err)
			}
			r = conductor.Run{Repo: lo.GitHubRepo, Unavailable: err.Error()}
		}
		out[strings.ToLower(lo.GitHubRepo)] = r
	}
	return out
}

// workerRun is run runID's part in worker builds: what a worker is granted
// is what the conductor's own build of the ticket would use.
func workerRun(ctx context.Context, o cli.RunOptions, p pack.Pack, runID int64, connectors []string) (conductor.Run, error) {
	remote, err := remoteURL(ctx, o.Repo, o.Remote)
	if err != nil {
		return conductor.Run{}, err
	}
	stack, err := workerStack(ctx, o, p.Dir)
	if err != nil {
		return conductor.Run{}, err
	}
	shapes := p.Git
	branch := func(t tracker.Ticket) string { return shapes.BranchName(t.Key, t.Title) }
	checks := make([]workerproto.CheckSpec, 0, len(o.Checks)+len(o.CILocalOnly))
	for _, c := range o.Checks {
		checks = append(checks, workerproto.CheckSpec{Name: c, Command: c})
	}
	for _, c := range o.CILocalOnly {
		checks = append(checks, workerproto.CheckSpec{Name: c, Command: c, Local: true})
	}
	return conductor.Run{
		ID: runID, Repo: o.GitHubRepo, Remote: remote, Base: o.Base,
		Branch: branch,
		Brief:  func(t tracker.Ticket) string { return scheduler.WorkerBrief(t.Key, branch(t), shapes.CommitShape()) },
		// A title takes its type and scope from what the pushed branch
		// changed, as a conductor build's does.
		Title: func(t tracker.Ticket, ch naming.Change) (string, error) {
			return shapes.PRTitleFor(t.Key, t.Title, ch)
		},
		TitleFits: func(t tracker.Ticket, title string) bool { return titleFits(shapes, t, title) },
		Unchanged: unchangedOnRemote(o.Repo, remote, o.Base),
		Checks:    checks, ReviewConnectors: connectors,
		Gate:        workerproto.GateSpec{MaxRounds: o.ReviewRounds, CheckTimeout: o.CheckTimeout},
		CommitShape: shapes.CommitShape(), CommitTemplate: shapes.Commit, Stack: stack, Hooks: workerHooks(o),
		Builder: builderSpec(o),
	}, nil
}

// unchangedOnRemote reads, in the conductor's clone dir, whether a head a
// worker pushed to the remote at url differs from base by no file. It
// fetches by address, so no ref of the clone moves under its sandboxes. An
// empty branch is a worker that pushed none: head is read against base alone.
func unchangedOnRemote(dir, url, base string) func(ctx context.Context, branch, head string) ([]string, bool, error) {
	return func(ctx context.Context, branch, head string) ([]string, bool, error) {
		// An empty head would read the clone's own HEAD.
		if head == "" {
			return nil, false, errors.New("read the pushed head: there is none")
		}
		fetch := []string{"-C", dir, "fetch", "--quiet", "--no-write-fetch-head", "--no-tags", "--", url, "refs/heads/" + base}
		if branch != "" {
			fetch = append(fetch, "refs/heads/"+branch)
		}
		//nolint:gosec // G204: git with a fixed subcommand, on the run's own repo, remote and branches.
		cmd := exec.CommandContext(ctx, "git", fetch...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, false, fmt.Errorf("fetch %s and %s: %w: %s", base, branch, err, strings.TrimSpace(string(out)))
		}
		//nolint:gosec // G204: as above.
		out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-remote", "--", url, "refs/heads/"+base).Output()
		if err != nil {
			return nil, false, fmt.Errorf("read %s on the remote: %w", base, err)
		}
		tip, _, found := strings.Cut(string(out), "\t")
		if !found {
			return nil, false, fmt.Errorf("read %s on the remote: it has no such branch", base)
		}
		return ship.GitUnchanged(tip)(ctx, dir, head)
	}
}

// titleFits says whether an open pull request's title may stay: it is in
// the title's shape and is not the one afm gives without reading the
// change, which worker builds once gave. A title a person set in the shape
// stays.
func titleFits(shapes naming.Shapes, t tracker.Ticket, title string) bool {
	return shapes.TitleMatches(t.Key, title) && title != shapes.PRTitle(t.Key, t.Title)
}

// workerHooks are what the run's agents' hooks and MCP servers need on a
// worker, as hookCommand and packServers give the conductor's own: the
// run's one-test command, the gate_tools' command patterns and the names
// of the servers the builder_tools belong to. Names only: each machine
// finds a server's settings in its own owner's config.
func workerHooks(o cli.RunOptions) workerproto.HookSpec {
	h := workerproto.HookSpec{TestCommand: o.TestCommand, BuilderConnectors: pack.ToolServers(o.BuilderTools)}
	for _, tool := range o.GateTools {
		if p, ok := gatecmd.Pattern(tool); ok {
			h.GateCommands = append(h.GateCommands, p)
		}
	}
	return h
}

// workerStack is the run's Compose stack as a worker brings it up in its
// own worktree, nil for a run with none. Its files are named from the
// repo's root, or from the pack's when they are in the run's pack, which a
// worker keeps its own copy of: those are marked, with the pack's
// version. One outside both cannot reach a worker, which refuses the run
// its workers rather than build there without the stack.
func workerStack(ctx context.Context, o cli.RunOptions, packDir string) (*workerproto.StackSpec, error) {
	if len(o.Compose) == 0 {
		return nil, nil
	}
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return nil, fmt.Errorf("find the repo: %w", err)
	}
	if packDir != "" {
		if packDir, err = filepath.Abs(packDir); err != nil {
			return nil, fmt.Errorf("find the pack: %w", err)
		}
	}
	s := &workerproto.StackSpec{SetupService: o.SetupService, RunnerImage: o.StackImage, RunnerEgress: o.StackEgress,
		TestCommand: o.StackTestCommand, Checks: slices.Clone(o.StackChecks), SetupChecks: slices.Clone(o.StackSetupChecks)}
	inPack := make([]bool, 0, len(o.Compose))
	for _, f := range o.Compose {
		name, packed, err := stackFileName(repo, packDir, f)
		if err != nil {
			return nil, err
		}
		s.Files = append(s.Files, name)
		inPack = append(inPack, packed)
	}
	if slices.Contains(inPack, true) {
		s.InPack, s.PackVersion = inPack, link.PackVersion(ctx, packDir)
	}
	if o.Setup != "" {
		s.Setup = []string{"sh", "-c", o.Setup}
	}
	return s, nil
}

// stackFileName is Compose file f named from the repo's root, or from the
// pack's and marked so when it is in the pack; a relative f is the repo's.
func stackFileName(repo, packDir, f string) (string, bool, error) {
	if !filepath.IsAbs(f) {
		return f, false, nil
	}
	if rel, ok := within(repo, f); ok {
		return rel, false, nil
	}
	if packDir != "" {
		if rel, ok := within(packDir, f); ok {
			return rel, true, nil
		}
	}
	return "", false, fmt.Errorf("the stack's Compose file %s is outside the repo and the pack, so a worker cannot bring the stack up", f)
}

// within is f named from dir, and whether f is inside dir.
func within(dir, f string) (string, bool) {
	rel, err := filepath.Rel(dir, f)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// remoteURL is the address of remote in the repo at dir, which workers
// clone and push to: they have no checkout of the conductor's.
func remoteURL(ctx context.Context, dir, remote string) (string, error) {
	//nolint:gosec // G204: git with a fixed subcommand, on the run's own repo and remote.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", remote).Output()
	if err != nil {
		return "", fmt.Errorf("read the address of remote %q in %s, which workers push to: %w", remote, dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// builderSpec is what o's builders and QA are allowed and refused beyond
// afm's own, as the conductor's builderArgs gives its own.
func builderSpec(o cli.RunOptions) workerproto.BuilderSpec {
	return workerproto.BuilderSpec{Allow: o.BuilderAllow, Tools: o.BuilderTools, Deny: o.BuilderDeny}
}

// builderSpecs are the builderSpec of the run's repo and of each other
// one, by owner/name in lower case.
func builderSpecs(o cli.RunOptions, lanes []cli.RunOptions) map[string]workerproto.BuilderSpec {
	out := map[string]workerproto.BuilderSpec{strings.ToLower(o.GitHubRepo): builderSpec(o)}
	for _, lo := range lanes {
		out[strings.ToLower(lo.GitHubRepo)] = builderSpec(withRunSettings(o, lo))
	}
	return out
}
