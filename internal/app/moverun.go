package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runTaker is what taking a plan's tickets from other runs needs of the
// store.
type runTaker interface {
	BuildingElsewhere(ctx context.Context, runID int64, key string) ([]int64, error)
	MoveTicketToRun(ctx context.Context, to int64, key string) ([]int64, error)
}

// takePlanned takes run runID's planned tickets from other runs, as
// takePlanned does, as its waiting plan is approved.
func (b *backend) takePlanned(ctx context.Context, runID int64) error {
	saved, err := b.st.GetPlan(ctx, runID)
	if err != nil {
		return apiErr(err)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return fmt.Errorf("read run %d's plan: %w", runID, err)
	}
	return takePlanned(ctx, b.st, runID, p, b.cfg.Log)
}

// takenOnPlanBase is onPlanBase once a new run has taken its planned
// tickets from the runs that held them before, however its plan was
// approved. A continued run's were taken when it first started,
// and may since have moved on to a newer run.
func takenOnPlanBase(ctx context.Context, st *store.Store, runID int64, o cli.RunOptions, p plan.Plan, log *slog.Logger) (cli.RunOptions, error) {
	if o.Continue == 0 {
		if err := takePlanned(ctx, st, runID, p, log); err != nil {
			return cli.RunOptions{}, err
		}
	}
	return onPlanBase(ctx, st, runID, o, p)
}

// liveWith is the run afm hold or afm drop acts on with no run named: the
// newest running run where key is in a state ok takes, else the newest
// run that has it, so a refusal names where it is. Otherwise a refusal
// could name a stopped run while the ticket builds in another.
func (b *backend) liveWith(ctx context.Context, key string, ok func(store.Ticket) bool) (store.Run, store.Ticket, error) {
	latest, err := b.st.LatestRun(ctx)
	if err != nil {
		return store.Run{}, store.Ticket{}, apiErr(err)
	}
	for id := latest.ID; id > 0; id-- {
		t, err := b.st.GetTicket(ctx, id, key)
		if errors.Is(err, store.ErrNotFound) || err == nil && !ok(t) {
			continue
		}
		if err != nil {
			return store.Run{}, store.Ticket{}, err //nolint:wrapcheck // store errors say what failed
		}
		r, err := b.st.GetRun(ctx, id)
		if err != nil {
			return store.Run{}, store.Ticket{}, err //nolint:wrapcheck // as above
		}
		if r.State == store.RunRunning {
			return r, t, nil
		}
	}
	r, t, err := b.newestWith(ctx, key)
	return r, t, apiErr(err)
}

// takePlanned moves each ticket p plans out of the other runs that hold it
// without building it into run runID, so only runID builds it: a ticket
// resumed with --replan and planned again in a new run would otherwise
// also build in its old run, still running, without the lease the new run
// gave it. A ticket with a builder at work in another running run is
// refused with those runs named, before anything moves, as a ticket builds
// in one run.
func takePlanned(ctx context.Context, st runTaker, runID int64, p plan.Plan, log *slog.Logger) error {
	keys := p.Keys()
	var busy []string
	for _, key := range keys {
		runs, err := st.BuildingElsewhere(ctx, runID, key)
		if err != nil {
			return err //nolint:wrapcheck // store errors say what failed
		}
		for _, id := range runs {
			busy = append(busy, fmt.Sprintf("%s is building in run %d (afm hold %s --run %d)", key, id, key, id))
		}
	}
	if len(busy) > 0 {
		return fmt.Errorf("run %d's plan has tickets another running run builds, and a ticket builds in one run: %s; hold them there first: %w",
			runID, strings.Join(busy, "; "), api.ErrConflict)
	}
	for _, key := range keys {
		moved, err := st.MoveTicketToRun(ctx, runID, key)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		for _, id := range moved {
			log.Info("a ticket planned again left its earlier run", "ticket", key, "from_run", id, "to_run", runID)
		}
	}
	return nil
}
