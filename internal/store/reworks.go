package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Rework is a person sending a ticket's open pull request back to its
// builder with a note: RunID is the run that has the pull request open, PR
// its number. TakenAt is when that run acted on it, zero until then, and
// Outcome what it did, such as the round it started or why it refused.
type Rework struct {
	ID        int64
	RunID     int64
	TicketKey string
	By        string
	Note      string
	PR        int
	CreatedAt time.Time
	TakenAt   time.Time
	Outcome   string
}

// RequestRework keeps a rework until its run takes it.
func (s *Store) RequestRework(ctx context.Context, r Rework) (Rework, error) {
	what := fmt.Sprintf("send %s back to its builder in run %d", r.TicketKey, r.RunID)
	if strings.TrimSpace(r.TicketKey) == "" || strings.TrimSpace(r.By) == "" || strings.TrimSpace(r.Note) == "" {
		return Rework{}, fmt.Errorf("%s: a ticket, who asked and a note are required", what)
	}
	if r.PR <= 0 {
		return Rework{}, fmt.Errorf("%s: a pull request is required", what)
	}
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO reworks (run_id, ticket_key, requested_by, note, pr, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		r.RunID, r.TicketKey, r.By, r.Note, r.PR, now.Format(timeLayout))
	if err != nil {
		return Rework{}, err
	}
	r.ID, r.CreatedAt, r.TakenAt, r.Outcome = id, now, time.Time{}, ""
	return r, nil
}

// PendingReworks are the run's reworks it has not taken, oldest first.
func (s *Store) PendingReworks(ctx context.Context, runID int64) ([]Rework, error) {
	return s.reworks(ctx, fmt.Sprintf("list the pending reworks of run %d", runID),
		reworkSelect+` WHERE run_id = ? AND taken_at = '' ORDER BY id`, runID)
}

// ListReworks is every rework of key, in any run, oldest first.
func (s *Store) ListReworks(ctx context.Context, key string) ([]Rework, error) {
	return s.reworks(ctx, "list the reworks of "+key, reworkSelect+` WHERE ticket_key = ? ORDER BY id`, key)
}

const reworkSelect = `SELECT id, run_id, ticket_key, requested_by, note, pr, created_at, taken_at, outcome FROM reworks`

// TakeRework marks a rework acted on, saying what was done. An unknown one
// wraps ErrNotFound.
func (s *Store) TakeRework(ctx context.Context, id int64, outcome string) error {
	what := fmt.Sprintf("take rework %d", id)
	res, err := s.db.ExecContext(ctx, `UPDATE reworks SET taken_at = ?, outcome = ? WHERE id = ?`,
		s.now().UTC().Format(timeLayout), outcome, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return nil
}

func (s *Store) reworks(ctx context.Context, what, query string, arg any) ([]Rework, error) {
	rows, err := s.db.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []Rework{}
	for rows.Next() {
		var r Rework
		var created, taken string
		if err := rows.Scan(&r.ID, &r.RunID, &r.TicketKey, &r.By, &r.Note, &r.PR, &created, &taken, &r.Outcome); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if r.CreatedAt, err = parseTime(created); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if r.TakenAt, err = parseOptionalTime(taken); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
