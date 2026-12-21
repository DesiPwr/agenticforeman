package scheduler

import (
	"context"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/decision"
)

// addsCount is how many times people added tickets to the run by hand. A
// store that cannot be read counts none, so it never keeps a run open.
func (s *Scheduler) addsCount(ctx context.Context) int {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventTicketAdded)
	if err != nil {
		s.log.Warn("count the tickets added to the run by hand", "err", err)
		return 0
	}
	return len(evs)
}

// addedSincePoll reports whether a ticket was added to the run by hand
// since its last poll, which keeps the run open until a poll takes it in:
// a parked ticket named again is brought back only at a poll (see
// requeueHeld), and the listing after it joins or refuses the rest with
// why. Otherwise an afm run --continue --ticket add could be lost to an end
// in between.
func (s *Scheduler) addedSincePoll(ctx context.Context, l *loop) bool {
	return l.stopErr == nil && s.addsCount(ctx) > l.addsPolled
}

// heldForDecisions runs as the run would end: each ticket of the run not
// yet done that a decision still holds (open, or answered and to be applied
// by this run) keeps the run open, waiting for the answer, as a ready
// ticket held for one does. Otherwise a run could end seconds after holding
// a ticket for a decision, and the answer given later was
// recorded and never applied. A store that cannot be read lets
// the run end: it can be continued, while a run kept open on a guess could
// wait for ever.
func (s *Scheduler) heldForDecisions(ctx context.Context, l *loop) bool {
	if l.stopErr != nil || s.d.Decisions == nil {
		return false
	}
	holding, ok := s.holdingDecisions(ctx)
	if !ok || len(holding) == 0 {
		return false
	}
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the run's tickets held for a decision", "err", err)
		return false
	}
	waits := false
	for _, t := range saved {
		if t.State == StateDone || t.State == StateClosed || t.State == StateDropped {
			continue
		}
		d, held := decision.Holding(holding, t.Key)
		if !held {
			continue
		}
		waits = true
		l.decisionWaits[t.Key] = true
		if why := decision.Waits(d); l.awaiting[t.Key] != why {
			l.awaiting[t.Key] = why
			s.log.Log(ctx, slog.LevelInfo, "the run stays open for a decision", "ticket", t.Key, "decision", d.ID)
		}
	}
	return waits
}
