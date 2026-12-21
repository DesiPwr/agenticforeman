package store

import (
	"context"
	"fmt"
)

// PlanStart is how a planned run starts once a person approves its plan:
// Options are the run options as the app encoded them, kept whole, and
// ApproveOnly says approving starts nothing, leaving the run to afm run.
type PlanStart struct {
	RunID       int64
	Options     string
	ApproveOnly bool
}

// SetPlanStart keeps how a planned run starts, replacing any kept before.
// The run must exist.
func (s *Store) SetPlanStart(ctx context.Context, p PlanStart) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO plan_starts (run_id, options, approve_only) VALUES (?, ?, ?)
		 ON CONFLICT (run_id) DO UPDATE SET options = excluded.options, approve_only = excluded.approve_only`,
		p.RunID, p.Options, p.ApproveOnly)
	if err != nil {
		return fmt.Errorf("keep how run %d starts: %w", p.RunID, err)
	}
	return nil
}

// PlanStart is how a planned run starts once approved, or an error
// wrapping ErrNotFound when its plan was made without run options.
func (s *Store) PlanStart(ctx context.Context, runID int64) (PlanStart, error) {
	p := PlanStart{RunID: runID}
	err := s.db.QueryRowContext(ctx, `SELECT options, approve_only FROM plan_starts WHERE run_id = ?`, runID).
		Scan(&p.Options, &p.ApproveOnly)
	if err != nil {
		return PlanStart{}, notFound(err, fmt.Sprintf("get how run %d starts", runID))
	}
	return p, nil
}
