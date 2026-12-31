package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerBuilder builds the tickets the conductor grants this worker, by the
// same job afm worker run does: the ticket's stack, the builder, the run's
// checks, QA, the reviewer and their fix rounds, on the operator's own
// Claude Code login. The worker clones the repo from the remote its owner
// named for it.
type workerBuilder struct {
	repos []link.Repo
	// cfg is the job's: client, runtime, hub, hooks and home.
	cfg worker.Config
}

// newWorkerBuilder is the builder of a worker started with o in home,
// running its agents on rt, or on Claude Code when rt is nil.
func newWorkerBuilder(home string, repos []link.Repo, rt runtime.Runtime, log *slog.Logger) (*workerBuilder, error) {
	if rt == nil {
		d := api.DefaultSettings()
		r, err := claudecli.New(claudecli.Config{TimeCap: time.Duration(d.TurnTimeout), UsageMax: d.UsageMax})
		if err != nil {
			return nil, fmt.Errorf("start this worker's builder: %w", err)
		}
		rt = r
	}
	return &workerBuilder{repos: repos, cfg: worker.Config{
		Home: filepath.Join(home, ".afm", "builds"), Runtime: rt, Log: log,
		Before: readyBranch, Args: workerAgentArgs, Discard: true,
	}}, nil
}

// builds are this worker's builds under gate, asking desk for work.
func (w *workerBuilder) builds(machine string, slots int, desk fleet.WorkDesk, gate fleet.Gate) *fleet.Builds {
	var names []string
	for _, r := range w.repos {
		names = append(names, r.Name)
	}
	w.cfg.Machine = machine
	w.cfg.MayPublish = func(ctx context.Context, lease string) error {
		return gate.MayPublish(ctx, lease, workerproto.PublishBranch) //nolint:wrapcheck // it says the conductor refused, and why
	}
	return fleet.NewBuilds(fleet.BuildsConfig{
		Machine: machine, Desk: desk, Gate: gate, Slots: max(slots, 1), Repos: names, Job: w.run, Log: w.cfg.Log,
	})
}

// run does one grant's work, from this machine's own remote of its repo.
func (w *workerBuilder) run(ctx context.Context, g workerproto.WorkGrant) workerproto.Result {
	failed := func(err error) workerproto.Result {
		return workerproto.Result{Lease: g.Lease, Ticket: g.Ticket.Key, Branch: g.Plan.Branch,
			Outcome: workerproto.OutcomeFailed, Why: err.Error()}
	}
	i := slices.IndexFunc(w.repos, func(r link.Repo) bool { return strings.EqualFold(r.Name, g.Plan.Repo) })
	if i < 0 {
		return failed(fmt.Errorf("this machine does not serve %s", g.Plan.Repo))
	}
	g.Remote = w.repos[i].Remote
	if err := os.MkdirAll(w.cfg.Home, 0o750); err != nil {
		return failed(fmt.Errorf("make the builds' folder: %w", err))
	}
	return worker.RunGrant(ctx, w.cfg, g)
}

// workerAgentArgs are a connected worker's agents' flags, as the
// conductor gives its own: the builder edits and commits, QA and the
// reviewer read.
func workerAgentArgs(g workerproto.WorkGrant) worker.AgentArgs {
	var checks []string
	for _, c := range g.Checks {
		if !c.Local {
			checks = append(checks, c.Command)
		}
	}
	stackTest := g.Stack != nil
	return worker.AgentArgs{Builder: toolallow.BuilderArgs(nil), QA: qaArgs(checks, g.Hooks.TestCommand, stackTest),
		Reviewer: reviewerArgs("", nil, stackTest)}
}

// readyBranch readies a ticket's worktree for its builder: it holds a
// branch whose pushed commits are out of shape, and merges a moved base
// in, committing the resolved merge once the builder's turn ends.
func readyBranch(ctx context.Context, dir string, g workerproto.WorkGrant) (string, func(context.Context) error, error) {
	if err := pushedOutOfShape(ctx, dir, g); err != nil {
		return "", nil, err
	}
	conflicts, err := mergeMovedBase(ctx, dir, g)
	if err != nil || len(conflicts) == 0 {
		return "", nil, err
	}
	return mergeNote(g, conflicts), func(ctx context.Context) error {
		if err := checkResolved(ctx, dir, g, conflicts); err != nil {
			return err
		}
		return commitWork(ctx, dir, g)
	}, nil
}

// commitWork commits what the builder changed in dir, in the grant's
// commit shape; during a base merge the commit is the merge commit.
func commitWork(ctx context.Context, dir string, g workerproto.WorkGrant) error {
	if err := gitOut(ctx, dir, "add", "--all"); err != nil {
		return err
	}
	if err := undoUnshaped(ctx, dir, g); err != nil {
		return err
	}
	if gitOut(ctx, dir, "diff", "--cached", "--quiet") == nil {
		return nil
	}
	subject, err := commitSubject(ctx, dir, g)
	if err != nil {
		return err
	}
	return gitOut(ctx, dir, "commit", "--quiet", "-m", subject)
}
