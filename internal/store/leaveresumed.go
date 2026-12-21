package store

import (
	"context"
	"fmt"
)

// TicketResumed is the state of a ticket a person put back in the queue,
// which a run has not started building again yet. The scheduler's state
// of the same name is this one.
const TicketResumed = "resumed"

// LeaveResumedElsewhere removes key from every run other than runID, in the
// repo it is in in runID, where it is only resumed, and returns those runs.
// runID's build of it has reached review, so a resumed row elsewhere is
// stale: kept, it is the ticket's newest row in a newer run, and the merge
// line, the sweep and the inbox count it there as not yet built while its
// pull request waits in runID.
func (s *Store) LeaveResumedElsewhere(ctx context.Context, runID int64, key string) ([]int64, error) {
	what := fmt.Sprintf("leave %s resumed in runs other than %d", key, runID)
	repo, err := ticketRepo(ctx, s.db, runID, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return queryAll(ctx, s.db, what, scanID,
		`DELETE FROM tickets WHERE key = ? AND run_id != ? AND state = ? AND repo = ? COLLATE NOCASE RETURNING run_id`,
		key, runID, TicketResumed, repo)
}
