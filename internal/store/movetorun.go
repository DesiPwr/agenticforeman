package store

import (
	"context"
	"fmt"
)

// TicketMoved is the state of a ticket another run holds now (MovedTo).
// The scheduler's state of the same name is this one.
const TicketMoved = "moved"

// BuildingElsewhere are the running runs other than runID where key has a
// builder at work, in order. A ticket builds in one run, so a plan with it
// is refused while there are any.
func (s *Store) BuildingElsewhere(ctx context.Context, runID int64, key string) ([]int64, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("find where %s builds outside run %d", key, runID), scanID,
		`SELECT t.run_id FROM tickets t JOIN runs r ON r.id = t.run_id
		 WHERE t.key = ? AND t.run_id != ? AND t.state = ? AND r.state = ? ORDER BY t.run_id`,
		key, runID, TicketBuilding, RunRunning)
}

// MoveTicketToRun moves key out of every other run that holds it without
// building it, queued, held, stalled, resumed or interrupted, or left
// building in a run that no longer runs, recording each as moved to run
// to, and returns those runs. A run planned again with the ticket builds
// it alone: a ticket resumed with --replan once built in
// its old run as well as the new one. It is one statement, so a
// row that starts building meanwhile in a running run is never moved.
func (s *Store) MoveTicketToRun(ctx context.Context, to int64, key string) ([]int64, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("move %s to run %d", key, to), scanID,
		`UPDATE tickets SET state = ?, waits = '', moved_to = ?, updated_at = ?
		 WHERE key = ? AND run_id != ? AND (
		   state IN ('queued', 'held', 'stalled', ?, ?)
		   OR state = ? AND (SELECT r.state FROM runs r WHERE r.id = tickets.run_id) != ?)
		 RETURNING run_id`,
		TicketMoved, to, s.stamp(), key, to, TicketResumed, TicketInterrupted, TicketBuilding, RunRunning)
}
