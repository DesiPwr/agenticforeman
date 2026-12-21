package scheduler

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventLeftResumed is written to a run that had a ticket only resumed when
// another run's build of it reached review, and the ticket left it. Its
// body says which run has it now, with which pull request.
const EventLeftResumed = "left_resumed"

// leaveResumedElsewhere takes the ticket out of every other run that has
// it only resumed, now that this run's build of it opened or updated pull
// request pr. A resumed row elsewhere is no longer true, and in a newer run
// it is the ticket's newest: the merge line counted it there as
// "resumed" and never marked its green draft ready.
func (s *Scheduler) leaveResumedElsewhere(ctx context.Context, key string, pr int) {
	left, err := s.d.Store.LeaveResumedElsewhere(ctx, s.cfg.RunID, key)
	if err != nil {
		s.log.Warn("take the ticket out of the runs that had it resumed", "ticket", key, "err", err)
		return
	}
	for _, id := range left {
		body := fmt.Sprintf("reached review in run %d with pull request #%d, so it left this run, which had it resumed and had not built it",
			s.cfg.RunID, pr)
		if _, err := s.d.Store.AppendEvent(ctx, store.Event{RunID: id, Kind: EventLeftResumed, Subject: key, Body: body}); err != nil {
			s.log.Warn("say the ticket left a run that had it resumed", "ticket", key, "run", id, "err", err)
		}
		s.log.Info("a ticket another run had resumed reached review here; it left that run", "ticket", key, "pr", pr, "left_run", id)
	}
}
