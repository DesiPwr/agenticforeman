package scheduler

import (
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// personHoldKinds are the events that leave a ticket held for a person: a
// stall nobody answered with a retry, and an operator's afm hold.
var personHoldKinds = append(slices.Clone(heldStallKinds), EventHeldByOperator)

// heldSince reports whether key was held for a person in this run at or
// after the resume r was recorded. A ticket stalled, a person resumed it
// while the architect decided, and the architect then held it: the resume,
// never taken by a build, is older than the hold and must not bring it back
// on a restart. A store that cannot be read reports a hold, so a
// ticket is never built on a doubt.
func (s *Scheduler) heldSince(ctx context.Context, key string, r store.Resume) bool {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, personHoldKinds...)
	if err != nil {
		s.log.Warn("read the ticket's holds", "ticket", key, "err", err)
		return true
	}
	return slices.ContainsFunc(evs, func(e store.Event) bool { return !e.CreatedAt.Before(r.CreatedAt) })
}
