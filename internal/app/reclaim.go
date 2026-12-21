package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// defaultStalledKeep is how long a stalled ticket's sandbox is kept when the
// run does not say.
const defaultStalledKeep = 7 * 24 * time.Hour

// runToEnd builds run runID, then reclaims stalled sandboxes past keep, then
// records how the run ended: finished only when every ticket it planned is
// done or dropped, else stopped. Cleanup runs however the run ended, on its own
// context, since a stopped run is as done with its worktrees as a finished
// one. A failed cleanup is logged, not returned: the run itself went fine,
// and afm gc can try again.
func runToEnd(ctx context.Context, st *store.Store, runID int64, build func(context.Context) error,
	sbx reclaimer, keep time.Duration, log *slog.Logger) error {
	runErr := build(ctx)
	reclaimStalled(context.WithoutCancel(ctx), st, sbx, keep, log)
	// A scheduler with nothing left it can do returns nil, even when what is
	// left is held or stalled: that run stopped, so it can be continued.
	if runErr == nil {
		runErr = unfinished(context.WithoutCancel(ctx), st, runID)
	}
	state := store.RunFinished
	if runErr != nil {
		state = store.RunStopped
	}
	how := endHow(ctx, runErr)
	if err := st.EndRun(context.WithoutCancel(ctx), runID, state, how); err != nil {
		return errors.Join(runErr, fmt.Errorf("record run end: %w", err))
	}
	return runErr
}

// endHow is how a run that returned runErr ended, as a proven server's
// release reads it: a person's stop, a shutdown, a held ticket or a tracker
// that kept failing is no fault of the release, while a stalled ticket or
// an afm error is.
func endHow(ctx context.Context, runErr error) string {
	var left unfinishedError
	switch {
	case runErr == nil:
		return store.RunEndFinished
	case ctx.Err() != nil, errors.Is(runErr, scheduler.ErrWeeklyCap), errors.Is(runErr, scheduler.ErrTrackerDown):
		return store.RunEndStopped
	case errors.As(runErr, &left):
		for _, t := range left.l.open {
			if t.State == scheduler.StateStalled {
				return store.RunEndStalled
			}
		}
		return store.RunEndStopped
	}
	return store.RunEndError
}

// reclaimStalled removes stalled tickets' sandboxes past keep, sparing what
// any running run builds: runs share the repository's worktrees.
func reclaimStalled(ctx context.Context, st *store.Store, sbx reclaimer, keep time.Duration, log *slog.Logger) {
	busy, err := building(ctx, st)
	if err != nil {
		log.Warn("reclaim stalled sandboxes: read what is building", "err", err)
		return
	}
	keys, err := sbx.Reclaim(ctx, keep, busy)
	if len(keys) > 0 {
		log.Info("reclaimed stalled sandboxes past their keep", "keep", keep, "tickets", keys)
	}
	if err != nil {
		log.Warn("reclaim stalled sandboxes", "err", err)
	}
}

// building returns the tickets any running run is building. Runs overlap, so
// the latest run's tickets alone would leave an older run's open to gc.
// Runs are few, so every one is read.
func building(ctx context.Context, st *store.Store) (map[string]bool, error) {
	latest, err := st.LatestRun(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := map[string]bool{}
	for id := latest.ID; id > 0; id-- {
		if err := addBuilding(ctx, st, id, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// addBuilding adds to out the tickets run id is building, if it is running.
func addBuilding(ctx context.Context, st *store.Store, id int64, out map[string]bool) error {
	r, err := st.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && r.State != store.RunRunning) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	tickets, err := st.ListTickets(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	for _, t := range tickets {
		if t.State == scheduler.StateBuilding {
			out[t.Key] = true
		}
	}
	return nil
}
