package store

import (
	"cmp"
	"context"
	"fmt"
	"time"
)

// Run states.
const (
	RunPlanned  = "planned" // plan made, not started building
	RunRunning  = "running"
	RunStopped  = "stopped"
	RunFinished = "finished"
)

// Plan is the architect's plan for one run. Body is the plan as the plan
// package wrote it; the store keeps it whole.
type Plan struct {
	RunID      int64
	Body       string
	CreatedAt  time.Time
	ApprovedBy string
	ApprovedAt time.Time
}

// Approved reports whether a person approved the plan.
func (p Plan) Approved() bool { return !p.ApprovedAt.IsZero() }

// SavePlan stores a run's plan, replacing any earlier one. A replaced plan
// loses its approval: a person approves what will be built, not an older
// plan. The run must exist.
func (s *Store) SavePlan(ctx context.Context, runID int64, body string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO plans (run_id, body, created_at) VALUES (?, ?, ?)
		 ON CONFLICT (run_id) DO UPDATE SET
		   body = excluded.body, created_at = excluded.created_at, approved_by = '', approved_at = ''`,
		runID, body, s.stamp())
	if err != nil {
		return fmt.Errorf("save plan of run %d: %w", runID, err)
	}
	return nil
}

// JoinedPlan replaces a run's plan with body, the same plan with a ticket
// joined after approval, keeping its approval; a run with no plan
// is an error wrapping ErrNotFound.
func (s *Store) JoinedPlan(ctx context.Context, runID int64, body string) error {
	return execOne(ctx, s.db, fmt.Sprintf("save the joined plan of run %d", runID),
		`UPDATE plans SET body = ? WHERE run_id = ?`, body, runID)
}

// EventOverlapClassed is written when an operator classes an overlap of a
// run's plan. Its subject is the pair's keys and its body the
// overlap as the plan package records it; a running run applies it to its
// plan at its next look.
const EventOverlapClassed = "overlap_classed"

// OverlapClassed replaces a run's plan with body, the same plan with an
// overlap the operator classed, keeping its approval, and writes the class
// as an event, together. A run with no plan is an error wrapping
// ErrNotFound.
func (s *Store) OverlapClassed(ctx context.Context, runID int64, body, pair, overlap string) error {
	return s.planChanged(ctx, runID, body, EventOverlapClassed, pair, overlap,
		fmt.Sprintf("record the overlap class of %s in run %d", pair, runID))
}

// EventContractWaitReleased is written when an operator releases a
// ticket's wait on a contract another writes. Its subject is the
// waiting ticket and the writer, and its body the release as the plan
// package records it; a running run applies it to its plan at its next look.
const EventContractWaitReleased = "contract_wait_released"

// ContractWaitReleased replaces a run's plan with body, the same plan with
// a contract wait the operator released, keeping its approval, and writes
// the release as an event, together. A run with no plan is an error
// wrapping ErrNotFound.
func (s *Store) ContractWaitReleased(ctx context.Context, runID int64, body, pair, release string) error {
	return s.planChanged(ctx, runID, body, EventContractWaitReleased, pair, release,
		fmt.Sprintf("record the contract wait release of %s in run %d", pair, runID))
}

// planChanged replaces a run's plan with body, keeping its approval, and
// writes an event of kind with subject and eventBody, together.
func (s *Store) planChanged(ctx context.Context, runID int64, body, kind, subject, eventBody, what string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE plans SET body = ? WHERE run_id = ?`, body, runID)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("%s: %w", what, cmp.Or(err, ErrNotFound))
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (run_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		runID, kind, subject, eventBody, s.stamp()); err != nil {
		return fmt.Errorf("%s: log it: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}

// ClassedPlan replaces a run's plan with body, the same plan with its
// overlaps classed when its run starts, keeping its approval: the
// classes are read from what was approved. A run with no plan is an error
// wrapping ErrNotFound.
func (s *Store) ClassedPlan(ctx context.Context, runID int64, body string) error {
	return execOne(ctx, s.db, fmt.Sprintf("save the classed plan of run %d", runID),
		`UPDATE plans SET body = ? WHERE run_id = ?`, body, runID)
}

// ApprovePlan records who approved a run's plan, or returns an error wrapping
// ErrNotFound when the run has none.
func (s *Store) ApprovePlan(ctx context.Context, runID int64, by string) error {
	return execOne(ctx, s.db, fmt.Sprintf("approve plan of run %d", runID),
		`UPDATE plans SET approved_by = ?, approved_at = ? WHERE run_id = ?`, by, s.stamp(), runID)
}

// GetPlan returns a run's plan, or an error wrapping ErrNotFound.
func (s *Store) GetPlan(ctx context.Context, runID int64) (Plan, error) {
	p, err := scanPlan(s.db.QueryRowContext(ctx,
		`SELECT run_id, body, created_at, approved_by, approved_at FROM plans WHERE run_id = ?`, runID))
	if err != nil {
		return Plan{}, notFound(err, fmt.Sprintf("get plan of run %d", runID))
	}
	return p, nil
}

// LatestPlannedRun returns the newest run of an epic in a repo that is
// planned and not started, or an error wrapping ErrNotFound.
func (s *Store) LatestPlannedRun(ctx context.Context, epic, repo string) (Run, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM runs WHERE epic = ? AND `+holdsRepoSQL("id")+` AND state = ? ORDER BY id DESC LIMIT 1`,
		epic, repo, repo, RunPlanned).Scan(&id)
	if err != nil {
		return Run{}, notFound(err, fmt.Sprintf("planned run of %s in %s", epic, repo))
	}
	return s.GetRun(ctx, id)
}

// LaterPlan returns the newest run of r's epic and repo started after r
// that has a plan, in any state, or an error wrapping ErrNotFound. Its plan
// took the place of r's.
func (s *Store) LaterPlan(ctx context.Context, r Run) (Run, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT r.id FROM runs r JOIN plans p ON p.run_id = r.id
		 WHERE r.epic = ? AND `+holdsRepoSQL("r.id")+` AND r.id > ? ORDER BY r.id DESC LIMIT 1`,
		r.Epic, r.Repo, r.Repo, r.ID).Scan(&id)
	if err != nil {
		return Run{}, notFound(err, fmt.Sprintf("plan of %s in %s after run %d", r.Epic, r.Repo, r.ID))
	}
	return s.GetRun(ctx, id)
}

// PlansAfter returns the plans of runs started after the run runID, of any
// epic, newest first.
func (s *Store) PlansAfter(ctx context.Context, runID int64) ([]Plan, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list plans after run %d", runID), scanPlan,
		`SELECT run_id, body, created_at, approved_by, approved_at FROM plans WHERE run_id > ? ORDER BY run_id DESC`, runID)
}

// LatestShownRun returns the newest run of an epic in a repo that is planned
// or running, the one afm plan --show prints, or an error wrapping
// ErrNotFound. A running run's plan is what is being built, so it is shown
// as well as one waiting for approval.
func (s *Store) LatestShownRun(ctx context.Context, epic, repo string) (Run, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM runs WHERE epic = ? AND `+holdsRepoSQL("id")+` AND state IN (?, ?) ORDER BY id DESC LIMIT 1`,
		epic, repo, repo, RunPlanned, RunRunning).Scan(&id)
	if err != nil {
		return Run{}, notFound(err, fmt.Sprintf("planned or running run of %s in %s", epic, repo))
	}
	return s.GetRun(ctx, id)
}

func scanPlan(sc scanner) (Plan, error) {
	var p Plan
	var created, approved string
	if err := sc.Scan(&p.RunID, &p.Body, &created, &p.ApprovedBy, &approved); err != nil {
		return Plan{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return Plan{}, err
	}
	if p.ApprovedAt, err = parseOptionalTime(approved); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// OrderLinkedPlan replaces a run's plan with body, the same plan with the
// tracker links written for its order recorded when its run starts, keeping
// its approval. A run with no plan is an error wrapping ErrNotFound.
func (s *Store) OrderLinkedPlan(ctx context.Context, runID int64, body string) error {
	return execOne(ctx, s.db, fmt.Sprintf("save run %d's plan with its order's tracker links", runID),
		`UPDATE plans SET body = ? WHERE run_id = ?`, body, runID)
}

// EventBlockerUnlinked is written when a running run drops a tracker
// blocker from a ticket's plan entry, its tracker link removed.
// Its subject is the ticket and the blocker, and its body the blocker.
const EventBlockerUnlinked = "blocker_unlinked"

// BlockerUnlinked replaces a run's plan with body, the same plan with
// blocker dropped from ticket's entry, keeping its approval, and writes
// the drop as an event, together. A run with no plan is an error wrapping
// ErrNotFound.
func (s *Store) BlockerUnlinked(ctx context.Context, runID int64, body, ticket, blocker string) error {
	return s.planChanged(ctx, runID, body, EventBlockerUnlinked, ticket+" "+blocker, blocker,
		fmt.Sprintf("record %s's tracker link to %s removed in run %d", ticket, blocker, runID))
}

// EventPlanHeldDropped is written when a running run takes a ticket it
// dropped off its plan's held list. Its subject is the ticket.
const EventPlanHeldDropped = "plan_held_dropped"

// PlanHeldDropped replaces a run's plan with body, the same plan without
// ticket on its held list, keeping its approval, and writes it as an
// event, together. A run with no plan is an error wrapping ErrNotFound.
func (s *Store) PlanHeldDropped(ctx context.Context, runID int64, body, ticket string) error {
	return s.planChanged(ctx, runID, body, EventPlanHeldDropped, ticket, "dropped from the run",
		fmt.Sprintf("record %s off run %d's held list", ticket, runID))
}
