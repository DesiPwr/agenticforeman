package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// holdUncommitted turns a *ship.NoChange from Publish into an error that
// stalls the ticket, its worktree kept, when the worktree holds work nobody
// committed: the branch changes no file, but the builder did, and finishing
// the ticket would destroy it. Any other err is returned as it is.
func (j *job) holdUncommitted(ctx context.Context, err error) error {
	var none *ship.NoChange
	if !errors.As(err, &none) {
		return err
	}
	left, readErr := j.uncommitted(ctx)
	if readErr != nil {
		return fmt.Errorf("branch %s changes no file, but its worktree could not be read for uncommitted work: %w", none.Branch, readErr)
	}
	if len(left) == 0 {
		return err
	}
	return fmt.Errorf("branch %s changes no file, but the worktree holds uncommitted work, so the ticket is not finished: "+
		"commit it or remove it: %s", none.Branch, strings.Join(left, ", "))
}

// uncommitted are the paths the job's worktree holds uncommitted, sorted,
// leaving out what afm's own checks wrote and nobody has written since.
func (j *job) uncommitted(ctx context.Context) ([]string, error) {
	tree, err := checkoutput.ReadTree(ctx, j.sb.Dir)
	if err != nil {
		return nil, err
	}
	if st, ok := j.s.d.Store.(checkoutput.Lister); ok && len(tree.Files) > 0 {
		written, err := checkoutput.Written(ctx, st, j.s.cfg.RunID, j.t.Key)
		if err != nil {
			return nil, err
		}
		output, err := checkoutput.Present(ctx, j.sb.Dir, written)
		if err != nil {
			return nil, fmt.Errorf("read the worktree for check output: %w", err)
		}
		for _, f := range output {
			delete(tree.Files, f.Path)
		}
	}
	return slices.Sorted(maps.Keys(tree.Files)), nil
}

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
