package store

import (
	"context"
	"fmt"
)

// UnappliedPersonDecisions returns every run's answered decisions not yet
// applied, oldest first. An intake's questions have no run and are left
// out.
func (s *Store) UnappliedPersonDecisions(ctx context.Context) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, "list unapplied decisions", scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d
		 WHERE d.state = ? AND d.applied_at = '' AND d.run_id IS NOT NULL ORDER BY d.id`, PersonDecisionAnswered)
}

// RunPendingPersonDecisions returns the decisions still to come to an end
// for run runID: open, or answered and not yet applied, filed by the run
// or naming one of its tickets, oldest first.
func (s *Store) RunPendingPersonDecisions(ctx context.Context, runID int64) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list run %d's pending decisions", runID), scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d
		 WHERE (d.state = ? OR (d.state = ? AND d.applied_at = ''))
		   AND (d.run_id = ? OR EXISTS (SELECT 1 FROM json_each(d.tickets) j JOIN tickets t ON t.run_id = ? AND t.key = j.value))
		 ORDER BY d.id`, PersonDecisionOpen, PersonDecisionAnswered, runID, runID)
}
