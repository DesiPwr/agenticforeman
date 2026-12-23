package scheduler

import (
	"context"
	"strings"
)

// queuedWait reports whether why is a turn in the run's own queue: a free
// builder, the ticket's own running builder, capacity on a machine, a
// machine under the plan usage limit, or the machine it is
// pinned to. A ticket waiting so is not stuck whatever its
// tracker status, since the run starts it once the room frees.
func queuedWait(why string) bool {
	return why == WaitBuilder || why == WaitBuilderRunning || strings.HasPrefix(why, WaitCapacity) ||
		strings.HasPrefix(why, WaitPlanUsage) || strings.HasPrefix(why, WaitPinned)
}

// stillWaits puts a ticket kept waiting for a machine back among those the
// run goes on for. The listing that did not have it ready forgot it
// (forgetRoomWaits, and pinWaits starting afresh), and the wait clears by
// itself, so the run must not end on it.
func (l *loop) stillWaits(key, why string) {
	switch {
	case strings.HasPrefix(why, WaitCapacity), strings.HasPrefix(why, WaitPlanUsage):
		l.roomWait[key] = true
	case strings.HasPrefix(why, WaitPinned):
		l.pinWaits[key] = true
	}
}

// keepQueued keeps a ticket waiting its turn in the queue when the tracker
// no longer lists it ready. Found in the in-progress status, it keeps its
// wait. Waiting for a builder or capacity, nothing is building it and
// nothing moves it back, so it is moved back to the ready status to start
// once the room frees; a move that fails is tried again at the next
// listing, the ticket still queued. Waiting for its own running builder,
// it is left where that builder, perhaps another run's, put it. Any other
// status leaves it waiting for the tracker, as before.
func (s *Scheduler) keepQueued(ctx context.Context, l *loop, key string) {
	why := l.waits[key]
	if s.trackerTicket(ctx, key).Status != s.cfg.InProgressState {
		s.markQueued(ctx, l, key, WaitTracker)
		return
	}
	s.markQueued(ctx, l, key, why)
	l.stillWaits(key, why)
	if why == WaitBuilderRunning {
		return
	}
	if err := s.moveTo(ctx, key, s.cfg.Query.State); err != nil {
		s.log.Warn("move a ticket waiting its turn back to the ready status; tried again at the next listing",
			"ticket", key, "waits", why, "err", err)
		return
	}
	s.log.Info("moved back to the ready status: it waits its turn, and nothing is building it", "ticket", key, "waits", why)
}
