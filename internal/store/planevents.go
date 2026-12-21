package store

import (
	"context"
	"fmt"
)

// CountPlanEvents counts the ticket's events of kind whose JSON body sets
// field, across this run and every other run of the same plan where the
// ticket was built in the same repo, as TicketRetried reads its one retry.
// afm counts its host-side retries a plan with it.
func (s *Store) CountPlanEvents(ctx context.Context, runID int64, key, kind, field string) (int, error) {
	repo, err := ticketRepo(ctx, s.db, runID, key)
	if err != nil {
		return 0, fmt.Errorf("count %s events of %s: %w", kind, key, err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events e JOIN runs r ON r.id = e.run_id
		 WHERE e.subject = ? AND e.kind = ?
		   AND CASE WHEN json_valid(e.body) THEN COALESCE(json_extract(e.body, '$.' || ?), '') END <> ''
		   AND COALESCE((SELECT t.repo FROM tickets t WHERE t.run_id = r.id AND t.key = e.subject), r.repo) = ? COLLATE NOCASE
		   AND `+planRoot("r")+` = (SELECT `+planRoot("x")+` FROM runs x WHERE x.id = ?)`,
		key, kind, field, repo, runID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count %s events of %s in run %d: %w", kind, key, runID, err)
	}
	return n, nil
}
