package scheduler

import (
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventHeldWaiting is written when the run's end holds a ticket still
// waiting (a blocker, a conflict set, a lease, a merge); its body is why.
// It is a later word than any stall before it, so the next start lists the
// ticket again rather than keeping it held for a person: otherwise a ticket stayed
// held behind blockers long closed, as its last stall had been for a person.
const EventHeldWaiting = "held_waiting"

// requeueHeld runs on each poll: it reads again the hold of every ticket
// the loop keeps held and requeues each whose hold is a wait that no longer
// holds. A consumer held for its producers goes back once one may
// build or merge; one held for afm's own failure (worktree, stack, Docker,
// an interrupted turn) is built again, once a start, so a failure that
// lasts leaves it held rather than looping. Holds for a person stay. The
// tickets held for a wait are kept for the cycle check (see notStarted).
func (s *Scheduler) requeueHeld(ctx context.Context, l *loop) {
	l.heldWaits = map[string]bool{}
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read held tickets to requeue", "err", err)
		return
	}
	for _, t := range saved {
		if t.State != StateHeld || !l.seen[t.Key] || s.atWork(l, t.Key) || l.requestWaits[t.Key] != nil {
			continue
		}
		if OutByPerson(t) {
			s.bringBackParked(ctx, l, t)
			continue
		}
		if l.orphans[t.Key] {
			s.requeueOrphan(ctx, l, t.Key)
			continue
		}
		s.requeueAfmHold(ctx, l, t)
	}
}

// requeueOrphan lists again a consumer held because no producer of a
// surface it consumes would freeze a contract or merge, once one may.
func (s *Scheduler) requeueOrphan(ctx context.Context, l *loop, key string) {
	l.heldWaits[key] = true
	if s.orphaned(ctx, l, key) {
		return
	}
	delete(l.orphans, key)
	delete(l.seen, key)
	s.log.Info("requeued: a producer it waited for may build or merge now", "ticket", key)
}

// orphaned reports whether the consumer still has no way forward. A check
// that fails keeps it held, as it was.
func (s *Scheduler) orphaned(ctx context.Context, l *loop, key string) bool {
	unfrozen, err := s.d.Surfaces.UnfrozenConsumed(ctx, s.cfg.RunID, key)
	if err != nil {
		s.log.Warn("check a held consumer's contracts", "ticket", key, "err", err)
		return true
	}
	if len(unfrozen) == 0 {
		return false
	}
	w, err := s.waitFor(ctx, l, key, unfrozen)
	if err != nil {
		s.log.Warn("check a held consumer's contracts", "ticket", key, "err", err)
		return true
	}
	return w.held != ""
}

// requeueAfmHold builds again a ticket the loop held for afm's own
// failure, as continuing the run would (resumeAfmHold), once a start.
func (s *Scheduler) requeueAfmHold(ctx context.Context, l *loop, t store.Ticket) {
	evs, ok := s.leftForPerson(ctx, t.Key)
	if !ok || t.Waits != "" || !slices.Contains(infraHolds, stallKind(evs)) {
		return
	}
	if l.requeued[t.Key] {
		l.heldWaits[t.Key] = true
		return
	}
	c := &carried{run: s.cfg.RunID, branch: t.Branch, pr: t.PR, session: s.builderSessions(ctx, s.cfg.RunID)[t.Key], attempt: t.Attempts}
	if !s.resumeAfmHold(ctx, l, t, c, evs) {
		return
	}
	l.heldWaits[t.Key], l.requeued[t.Key] = true, true
	delete(l.seen, t.Key)
	delete(l.left, t.Key)
}
