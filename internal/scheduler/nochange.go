package scheduler

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// finishUnchanged ends a ticket whose branch changed no file as a merged one
// ends, with no pull request: it is done in this run, its worktree goes, and
// the tracker moves it on, tried again later if that fails.
func (s *Scheduler) finishUnchanged(ctx context.Context, l *loop, r result) {
	l.left[r.key], l.merged[r.key] = true, true
	lane := s.lane(r.key)
	if err := lane.Sandboxes.Merged(ctx, r.sb); err != nil {
		s.log.Warn("retire worktree", "ticket", r.key, "err", err)
	}
	s.save(ctx, store.Ticket{Key: r.key, State: StateDone, Branch: r.sb.Branch, Attempts: max(r.attempt, 1)})
	s.endLeases(ctx, r.key)
	u := ship.Unmoved{Merged: ship.Merged{Key: r.key}, NoChange: true}
	if err := lane.Shipper.FinishMerge(ctx, u); err != nil {
		u.Err = err
		s.noteUnmoved(l, u)
	}
	s.log.Info("no code changed, so no pull request", "ticket", r.key)
}
