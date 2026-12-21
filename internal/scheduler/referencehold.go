package scheduler

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// recheckReference has the architect place key again when the plan holds
// it on the reference repo check and a person has since resumed it, by
// afm resume or by answering the question the hold asked, and reports
// whether it did. Placing it again runs the check again: it is planned
// once the check passes, or held with the new check's error and time.
// Holding it again with the stored reason would ignore the person: it
// would be held again naming the decision just answered, or a second
// after its resume, though the clone then had the commit.
// The replan saves the ticket queued, so a hold it ends in is kept.
func (s *Scheduler) recheckReference(ctx context.Context, l *loop, key string) bool {
	p := s.planNow()
	if p == nil || !p.HeldOnReference(key) || !s.savedResumed(ctx, key) {
		return false
	}
	s.replan(ctx, l, key, "", "its reference repo check runs again: a person resumed it", ReplanAsked{By: "afm"})
	return l.joining[key]
}

// savedResumed reports whether key is saved resumed in this run: a person
// put it back in the queue, by afm resume or an answer, since it was last
// held.
func (s *Scheduler) savedResumed(ctx context.Context, key string) bool {
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read whether a person resumed the ticket", "ticket", key, "err", err)
		}
		return false
	}
	return t.State == StateResumed
}
