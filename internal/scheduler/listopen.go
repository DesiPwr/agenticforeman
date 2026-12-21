package scheduler

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// listQuery is the run's query for this poll. A run of picked tickets
// leaves out those it finished: a done ticket has nothing more to build, and
// reading it again every poll spent the tracker's rate limit on a large run.
// One a person or QA sends back is no longer done, so it is
// listed again. When every picked ticket is done the keys are kept, since a
// keyed query with none is a project listing.
func (s *Scheduler) listQuery(ctx context.Context) tracker.Query {
	q := s.cfg.Query
	if !q.Keyed() {
		return q
	}
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the run's finished tickets; listing every picked one", "err", err)
		return q
	}
	done := map[string]bool{}
	for _, t := range saved {
		if t.State == StateDone {
			done[t.Key] = true
		}
	}
	var open []string
	for _, k := range q.Keys {
		if !done[k] {
			open = append(open, k)
		}
	}
	if len(open) > 0 {
		q.Keys = open
	}
	return q
}
