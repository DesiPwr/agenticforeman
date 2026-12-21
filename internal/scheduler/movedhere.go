package scheduler

import (
	"context"
	"fmt"
)

// WaitMovedBack is why a ticket waits once afm moved it back to the ready
// status: its build in this run ended without a builder and left it in
// progress.
const WaitMovedBack = "afm moved it back to the ready status after its build ended without a builder; " +
	"it starts when the run next reads the tracker"

// retryTakesQueued records a retry starting as a ticket started from the
// queue is: a ticket a person resumed while its stall was being decided may
// be waiting for a builder when the architect's retry takes one. It leaves
// the queue having taken the builder, and is seen, so the next listing
// neither drops it from the queue unbuilt nor holds it as stuck in the
// status its retry moved it to.
func (s *Scheduler) retryTakesQueued(ctx context.Context, l *loop, key string) {
	if l.queued[key] {
		s.scale.ticketEvent(ctx, EventSlotTaken, key, RoleBuilder)
		delete(l.queued, key)
	}
	l.seen[key] = true
	l.touched(key)
	s.started(ctx, l, key)
}

// movesInProgress records that a build this start launches moves key to
// the in-progress status, so a later listing knows afm, not a person, put
// it there.
func (l *loop) movesInProgress(key string) {
	l.movedHere[key] = true
}

// unstick puts back a ticket listPlanned found in progress with nothing
// building it, when afm moved it there in this start: its build ended
// without a builder, so it goes back to the ready status and the queue
// rather than being held as stuck. A move that fails holds it with that
// failure. It reports whether the ticket was afm's to put back; one a
// person or another tool moved is left to be held as stuck.
func (s *Scheduler) unstick(ctx context.Context, l *loop, key string) bool {
	if !l.movedHere[key] {
		return false
	}
	if err := s.moveTo(ctx, key, s.cfg.Query.State); err != nil {
		s.markStuck(ctx, l, key, fmt.Sprintf("afm moved it to %s to build it in this run, its build ended without a builder, "+
			"and moving it back to %s failed: %v; resume it to build it again", s.cfg.InProgressState, s.cfg.Query.State, err))
		return true
	}
	delete(l.movedHere, key)
	s.markQueued(ctx, l, key, WaitMovedBack)
	s.log.Info("moved back to the ready status: its build ended without a builder", "ticket", key)
	return true
}
