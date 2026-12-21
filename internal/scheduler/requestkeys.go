package scheduler

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// movesReady is r with each ticket it moves to named by its key, and
// whether it can be applied now. A move to the ticket a pending request
// files waits for that ticket; one whose target will never be
// filed, such as a rejected request's, fails and is open again for its
// person. Only an applied move needs its targets.
func (s *Scheduler) movesReady(ctx context.Context, d store.PersonDecision, r decision.Request) (decision.Request, bool) {
	if d.Answer != decision.RequestApply || r.Criterion == "" || len(r.MoveTo) == 0 {
		return r, true
	}
	resolved, err := decision.ResolveMoves(ctx, s.d.Decisions, d.RunID, r)
	if errors.Is(err, decision.ErrNotTicket) {
		s.failRequest(ctx, d, r, err)
		return r, false
	}
	if err != nil {
		s.log.Warn("read the tickets a ticket request moves to; the next poll tries again", "decision", d.ID, "err", err)
		return r, false
	}
	if pending := resolved.PendingMoves(); len(pending) > 0 {
		s.log.Info("a move waits for the ticket a pending request files", "decision", d.ID, "waits_for", pending)
		return r, false
	}
	return resolved, true
}

// readAskedKeys answers each of the run's asks for the tracker keys a
// builder's move names: the hub has no tracker, so it waits on this.
// A tracker that cannot read single tickets reads every key.
func (s *Scheduler) readAskedKeys(ctx context.Context) {
	asks, err := decision.UnansweredKeyAsks(ctx, s.d.Store, s.cfg.RunID)
	if err != nil {
		s.log.Warn("list the keys builders asked afm to read", "err", err)
		return
	}
	g, canRead := s.d.Tracker.(ticketGetter)
	for _, a := range asks {
		read := decision.KeysRead{Asked: a.ID}
		for _, k := range a.Keys {
			if !canRead {
				continue
			}
			if _, err := g.Get(ctx, k); err != nil {
				read.Unreadable = append(read.Unreadable, decision.UnreadableKey{Key: k, Why: err.Error()})
			}
		}
		if err := decision.AnswerKeys(ctx, s.d.Store, s.cfg.RunID, read); err != nil {
			s.log.Warn("answer which keys the tracker reads", "ticket", a.Ticket, "err", err)
		}
	}
}
