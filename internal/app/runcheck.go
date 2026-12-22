package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runChecks are what holds a run's run_check checks: disk holds each while
// a disk is low and stops one that fills it (nil checks no disk); timeout,
// when set, is the run's current check timeout, which each check takes over
// the one its build recorded; admit, when set, holds each
// in-stack check until its machine has room.
type runChecks struct {
	disk    *disk.Guard
	timeout func() time.Duration
	admit   sandbox.Admitter
	// docker, when set, is the Docker the run's stacks run on.
	docker sandbox.Docker
}

// withChecks runs build with the runner of the checks the run's builders
// ask for with run_check beside it, in this process, so a check outlives the
// builder session that asked for it, held as c says. Before any check
// runs, it stops those an earlier afm left running.
func withChecks(ctx context.Context, st *store.Store, runID int64, c runChecks, log *slog.Logger,
	build func(context.Context) error) error {
	checkproc.StopLeftovers(ctx, st, log)
	// So are in-stack check containers, whose memory the check queue would
	// otherwise hold every ticket behind.
	if c.docker != nil {
		sandbox.StopLeftoverChecks(ctx, c.docker, log)
	}
	r, err := checkrun.New(ctx, st, checkrun.Config{RunID: runID, Disk: c.disk, Log: log, Groups: st, Skip: onWorker(st),
		Timeout: c.timeout, Admit: c.admit, Held: operatorHeld(st, runID, log)})
	if err != nil {
		return err //nolint:wrapcheck // checkrun errors say what failed
	}
	return alongside(ctx, r.Run, build)
}

// operatorHeld is the check runner's Held: an operator's afm hold the run
// has taken holds the ticket's checks until afm resume. A hold that cannot
// be read holds nothing, so a store hiccup never stops a check.
func operatorHeld(st *store.Store, runID int64, log *slog.Logger) func(ctx context.Context, key string) (string, bool) {
	return func(ctx context.Context, key string) (string, bool) {
		h, held, err := scheduler.OperatorHold(ctx, st, runID, key)
		if err != nil && log != nil {
			log.Warn("read the operator's hold of a ticket", "ticket", key, "err", err)
		}
		return h.By, held
	}
}

// gateCheckTimeout is g's check timeout as the run's settings last set it,
// which the project tuner changes on every gate of the run at once; nil for
// a gate that does not say.
func gateCheckTimeout(g scheduler.Gate) func() time.Duration {
	rg, ok := g.(*review.Gate)
	if !ok {
		return nil
	}
	return func() time.Duration { return rg.CheckList().Timeout }
}

// hubToolTimeout is how long the CLI waits for one hub call: as long as a
// turn may run, and never less than a check may, so run_check returns a long
// check's result rather than the CLI giving up first.
func hubToolTimeout(o cli.RunOptions) time.Duration {
	return max(o.TimeCap, o.CheckTimeout+time.Minute)
}
