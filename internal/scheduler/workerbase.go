package scheduler

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// workerBaseRoundsSpent counts a base update round of key, a ticket pinned
// to a worker, and reports whether the run's fix rounds are spent on it
// already: a worker round that leaves the pull request still
// conflicting would otherwise be granted again every poll. The count
// starts again once the pull request merges cleanly (readConflicts).
func (s *Scheduler) workerBaseRoundsSpent(ctx context.Context, l *loop, key string) bool {
	if _, ok := s.pinnedToWorker(ctx, key); !ok {
		return false
	}
	if l.workerBaseRounds == nil {
		l.workerBaseRounds = map[string]int{}
	}
	if l.workerBaseRounds[key] >= s.ciRounds() {
		return true
	}
	l.workerBaseRounds[key]++
	return false
}

// stallWorkerBase stalls for a person a ticket whose pull request still
// conflicts with its base after rounds base update rounds on its pinned
// worker, naming the files that conflict. Its pull request stays open.
func (s *Scheduler) stallWorkerBase(ctx context.Context, w waitingPR, rounds int) result {
	base := s.lane(w.t.Key).Base
	err := fmt.Errorf("pull request %d still conflicts with %s in %s after %d base update rounds on its pinned worker, "+
		"so afm stopped handing it more: a person resolves the conflict, or resumes the ticket", w.pr, base, list(w.conflicts), rounds)
	s.recordEvent(ctx, w.t.Key, EventConflictsLeft, ConflictsLeft{Files: w.conflicts})
	s.stallEvent(ctx, w.t.Key, EventStalled, stallBody{Reason: err.Error(), PR: w.pr, Attempt: max(w.attempt, 1)})
	s.save(ctx, store.Ticket{Key: w.t.Key, State: StateStalled, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.log.Warn("stalled", "ticket", w.t.Key, "err", err)
	return result{key: w.t.Key, t: w.t, err: err}
}
