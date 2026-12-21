package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ErrTicketDone is a move refused because the tracker has the ticket in a
// done state, which afm never moves a ticket out of.
var ErrTicketDone = errors.New("the tracker has the ticket done, and afm never moves a ticket out of a done state")

// moveTo is every move the run makes in the tracker. A ticket the tracker
// has in a done state is never moved: afm once moved a merged
// ticket from Done back to In Progress. A move of one to an open state is
// refused with ErrTicketDone; a move to a done state, such as Done to the
// pack's after-merge Ready for QA, writes nothing and is no error, as the
// ticket is done already. A ticket whose status cannot be read is moved,
// as before.
func (s *Scheduler) moveTo(ctx context.Context, key, state string) error {
	if t, err := s.d.Tracker.Get(ctx, key); err == nil && tracker.Closed(t.Status, s.cfg.DoneState) {
		if tracker.Closed(state, s.cfg.DoneState) {
			return nil
		}
		return fmt.Errorf("move %s from %s to %s: %w", key, t.Status, state, ErrTicketDone)
	}
	// Its error is returned as the tracker wrote it, as callers had it.
	return s.d.Tracker.MoveTo(ctx, key, state)
}
