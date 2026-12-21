package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.Continuer = (*backend)(nil)

// ContinueRun starts a stopped run again with the options it started with:
// its open pull requests go on waiting, tickets that were building resume
// in their sessions, and nothing is rebuilt from scratch (the scheduler's
// carryOn). A finished run an older afm recorded with planned tickets not
// done is continued too. A run this server builds, one that finished with
// every ticket done or never started, and one an older afm started without
// keeping its options are refused. The capacity c gives replaces the run's
// own, and is kept with its options from then on. Settings its project
// changed since the run took them are taken from it (see
// withCurrentSettings). Checks the run was not
// given are read again from its project and pack (see withCurrentChecks),
// as is its check timeout when it was not given one (see
// withCurrentCheckTimeout).
func (b *backend) ContinueRun(ctx context.Context, ref api.RunRef, c api.ContinueOptions) (api.Run, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.Run{}, err
	}
	b.mu.Lock()
	_, live := b.active[r.ID]
	b.mu.Unlock()
	if live {
		return api.Run{}, fmt.Errorf("run %d is already running on this server: %w", r.ID, api.ErrConflict)
	}
	if ok, _, err := continuable(ctx, b.st, r); err != nil {
		return api.Run{}, err
	} else if !ok && r.State != store.RunRunning {
		return api.Run{}, fmt.Errorf("run %d is %s; only a stopped run, or one with planned tickets not done, can be continued: %w",
			r.ID, r.State, api.ErrConflict)
	}
	rs, err := b.st.RunStart(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return api.Run{}, fmt.Errorf("run %d was started by an older afm that did not keep its options, so it cannot be continued; "+
			"start a new run, which takes up its open pull requests: %w", r.ID, api.ErrConflict)
	}
	if err != nil {
		return api.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	var o cli.RunOptions
	if err := json.Unmarshal([]byte(rs.Options), &o); err != nil {
		return api.Run{}, fmt.Errorf("read run %d's options: %w", r.ID, err)
	}
	// A run a crash left running is interrupted first, recording its end,
	// so the last event read is after it.
	if r.State == store.RunRunning {
		if err := b.interruptLeft(ctx); err != nil {
			return api.Run{}, err
		}
	}
	// Read before it builds again, so a follower skips the end it had and
	// misses nothing of the new start.
	last, err := b.st.LastEventID(ctx, r.ID)
	if err != nil {
		return api.Run{}, err //nolint:wrapcheck // store errors say what failed
	}
	o = b.withCurrentSettings(ctx, r.ID, b.withTakenProject(ctx, r.ID, o))
	o = b.withCurrentCheckTimeout(ctx, r.ID, b.withCurrentChecks(ctx, r.ID, c.Apply(o)))
	o.Continue = r.ID
	got, err := b.StartRun(ctx, o)
	got.FromEvent = last
	return got, err
}

// keepRunStart keeps the options run r started with, so it can be
// continued, and clears any mark to continue it, as it now runs. It works
// on the server's own context: a request that ends meanwhile must not leave
// a run that cannot be continued. A failure wraps errOptionsNotKept, and the
// caller does not start the run.
func (b *backend) keepRunStart(ctx context.Context, r store.Run, o cli.RunOptions) error {
	ctx = context.WithoutCancel(ctx)
	o.Continue = 0
	body, err := json.Marshal(o)
	if err == nil {
		err = b.st.SetRunStart(ctx, r.ID, string(body))
	}
	if err == nil {
		err = b.st.MarkContinueOnStart(ctx, r.ID, false)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errOptionsNotKept, err)
	}
	return nil
}

// errOptionsNotKept is a run not started because its options could not be
// kept, so it could not be continued once stopped.
var errOptionsNotKept = errors.New("the run was not started, as its options could not be kept for afm run --continue")

// continueRuns continues, as the server starts, every run it stopped when
// it last ended and every run a crash left running. Runs a crash left are
// interrupted first, so their leases are freed whether or not they can be
// continued. A run that cannot be continued is logged and left stopped.
func (b *backend) continueRuns(ctx context.Context) {
	runs, err := b.st.RunsToContinue(ctx)
	if err != nil {
		b.cfg.Log.Error("read the runs to continue", "err", err)
		return
	}
	if err := b.interruptLeft(ctx); err != nil {
		b.cfg.Log.Error("interrupt the runs a crash left running", "err", err)
	}
	for _, r := range runs {
		if _, err := b.ContinueRun(ctx, api.RunRef(r.ID), api.ContinueOptions{}); err != nil {
			b.cfg.Log.Error("continue a run the server stopped", "run", r.ID, "err", err)
			continue
		}
		b.cfg.Log.Info("continued a run the server stopped", "run", r.ID)
	}
}

// interruptLeft interrupts the runs a crash left running, unless a start is
// under way, whose run would look crashed too (see beginStart).
func (b *backend) interruptLeft(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.starting > 0 {
		return nil
	}
	return b.interruptCrashed(ctx)
}

// markToContinue marks each run this server builds, but no person stopped,
// to be continued when the server next starts. b.mu must be held.
func (b *backend) markToContinue(ctx context.Context) {
	for id := range b.active {
		if b.stopped[id] {
			continue
		}
		if err := b.st.MarkContinueOnStart(ctx, id, true); err != nil {
			b.cfg.Log.Error("mark a run to continue when the server next starts", "run", id, "err", err)
		}
	}
}

// runToBuild is the run a start builds: the stopped run o continues, else
// the approved run afm run builds (see approvedRun), with its plan's
// overlaps classed.
func runToBuild(ctx context.Context, st *store.Store, o cli.RunOptions, by string, mk func(context.Context) (store.Run, error)) (store.Run, plan.Plan, error) {
	var r store.Run
	var p plan.Plan
	var err error
	if o.Continue != 0 {
		r, p, err = continuedRun(ctx, st, o)
	} else {
		r, p, err = approvedRun(ctx, st, o, by, mk)
	}
	if err != nil {
		return r, p, err
	}
	if err := classOverlaps(ctx, st, r.ID, &p); err != nil {
		return store.Run{}, plan.Plan{}, errors.Join(err, st.SetRunState(context.WithoutCancel(ctx), r.ID, store.RunStopped))
	}
	return r, p, nil
}

// classOverlaps classes the overlaps of a plan approved before they were
// classed, from what each ticket's plan defines or only adds to, and records
// each pair's class and reason with the plan. A pair it cannot
// class is held as before.
func classOverlaps(ctx context.Context, st *store.Store, runID int64, p *plan.Plan) error {
	if !p.ClassOverlaps() {
		return nil
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("record run %d's overlaps: %w", runID, err)
	}
	return st.ClassedPlan(ctx, runID, string(body)) //nolint:wrapcheck // store errors say what failed
}

// continuedRun is the stopped run o continues, set running again with its
// approved plan.
func continuedRun(ctx context.Context, st *store.Store, o cli.RunOptions) (store.Run, plan.Plan, error) {
	r, err := st.GetRun(ctx, o.Continue)
	if err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // store errors say what failed
	}
	if ok, _, err := continuable(ctx, st, r); err != nil {
		return store.Run{}, plan.Plan{}, err
	} else if !ok {
		return store.Run{}, plan.Plan{}, fmt.Errorf("run %d is %s; only a stopped run, or one with planned tickets not done, can be continued: %w",
			r.ID, r.State, ErrRefused)
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // as above
	}
	if !saved.Approved() {
		return store.Run{}, plan.Plan{}, fmt.Errorf("run %d's plan was never approved, so it cannot be continued: %w", r.ID, ErrRefused)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // plan errors say what failed
	}
	if err := st.SetRunState(ctx, r.ID, store.RunRunning); err != nil {
		return store.Run{}, plan.Plan{}, err //nolint:wrapcheck // as above
	}
	r.State = store.RunRunning
	return r, p, nil
}
