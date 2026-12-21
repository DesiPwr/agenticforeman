package scheduler

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// leaveMoved keeps the run from building a ticket a newer plan took while
// the run ran: the approval recorded its row here moved to that run. The
// run neither builds it nor counts it as its own, as when it continues
// with one moved (carryOn). A ticket resumed with --replan would otherwise
// build in its old run as well as the new one, without the new run's lease.
func (s *Scheduler) leaveMoved(ctx context.Context, l *loop) {
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the tickets that moved to another run", "err", err)
		return
	}
	for _, t := range saved {
		if t.State != StateMoved || l.inflight[t.Key] {
			continue
		}
		if !l.seen[t.Key] {
			s.log.Info("moved to another run, which builds it; this run leaves it", "ticket", t.Key, "to_run", t.MovedTo)
		}
		l.leave(t.Key)
	}
}

// leave forgets everything that would start key again in this run: its
// carried work, its place in the queue, and a stall or retry waiting, such
// as one paused on plan usage, which launchRetries would otherwise start
// and the run's end would hold over its moved row.
func (l *loop) leave(key string) {
	l.keepHeld(key)
	delete(l.continuing, key)
	delete(l.queued, key)
	delete(l.awaiting, key)
	delete(l.stalls, key)
	delete(l.retries, key)
}

// movedAway reports whether key's row in this run is moved to another
// run, which builds it now. A row that cannot be read is not.
func (s *Scheduler) movedAway(ctx context.Context, key string) bool {
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read whether the ticket moved to another run", "ticket", key, "err", err)
		}
		return false
	}
	return t.State == StateMoved
}

// leftMoved leaves key when it moved to another run since the run last
// polled, and reports whether it did: a retry or a stall's ruling that
// comes after the move must not start a builder here, nor hold its row.
func (s *Scheduler) leftMoved(ctx context.Context, l *loop, key string) bool {
	if !s.movedAway(ctx, key) {
		return false
	}
	s.log.Info("moved to another run, which builds it; this run leaves its retry", "ticket", key)
	l.leave(key)
	return true
}
