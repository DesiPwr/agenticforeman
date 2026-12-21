package scheduler

import (
	"cmp"
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket an operator marks first takes the next free builder ahead of
// every unmarked ticket of its run, whatever order they joined in.
// Marking changes only the order tickets are tried in: a marked
// ticket still waits for its blockers, frozen contracts and conflict sets,
// and while it waits an unmarked ticket may take the builder.
const (
	// EventTicketFirst marks its subject first in the run; its body is
	// who marked it.
	EventTicketFirst = "ticket_first"
	// EventTicketFirstCleared takes the mark off its subject again.
	EventTicketFirstCleared = "ticket_first_cleared"
)

// FirstMarks are the tickets marked first in a run, read from its first
// and cleared events oldest first, so each ticket's newest one wins.
func FirstMarks(evs []store.Event) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		switch e.Kind {
		case EventTicketFirst:
			out[e.Subject] = true
		case EventTicketFirstCleared:
			delete(out, e.Subject)
		}
	}
	return out
}

// markedFirst are the tickets marked first in the run. When the store
// cannot be read it is logged, and the run keeps its plan's order.
func (s *Scheduler) markedFirst(ctx context.Context) map[string]bool {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventTicketFirst, EventTicketFirstCleared)
	if err != nil {
		s.log.Warn("read the tickets marked first", "err", err)
		return nil
	}
	return FirstMarks(evs)
}

// firstOnes puts the tickets marked first ahead of the others, keeping
// each group's order.
func firstOnes(ready []tracker.Ticket, marked map[string]bool) []tracker.Ticket {
	if len(marked) == 0 {
		return ready
	}
	sorted := slices.Clone(ready)
	slices.SortStableFunc(sorted, func(a, b tracker.Ticket) int {
		return cmp.Compare(boolRank(!marked[a.Key]), boolRank(!marked[b.Key]))
	})
	return sorted
}
