package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrEditClosed is returned, wrapped, when a criteria edit already closed is
// closed again.
var ErrEditClosed = errors.New("already closed")

// CriteriaEdit is a change to a ticket's acceptance criteria that afm could
// not write, pending until a person closes it. It belongs to no run's life:
// RunID only says which run met it first, 0 for none.
type CriteriaEdit struct {
	ID        int64
	RunID     int64
	Ticket    string
	Add       []string
	Remove    []string
	Why       string
	CreatedAt time.Time
}

const criteriaEditColumns = `id, run_id, ticket, adds, removes, why, created_at`

// AddCriteriaEdit keeps e as pending. A change already pending, the same
// criteria to add to and remove from the same ticket, is kept once, taking
// e's reason.
func (s *Store) AddCriteriaEdit(ctx context.Context, e CriteriaEdit) (CriteriaEdit, error) {
	what := "keep the pending criteria edit of " + e.Ticket
	add, addErr := json.Marshal(e.Add)
	remove, removeErr := json.Marshal(e.Remove)
	// The order criteria are listed in does not make it another change.
	change, changeErr := json.Marshal([][]string{slices.Sorted(slices.Values(e.Add)), slices.Sorted(slices.Values(e.Remove))})
	if err := errors.Join(addErr, removeErr, changeErr); err != nil {
		return CriteriaEdit{}, fmt.Errorf("%s: %w", what, err)
	}
	out, err := scanCriteriaEdit(s.db.QueryRowContext(ctx,
		`INSERT INTO criteria_edits (run_id, ticket, change, adds, removes, why, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (ticket, change) WHERE closed_at = '' DO UPDATE SET why = excluded.why
		 RETURNING `+criteriaEditColumns,
		e.RunID, e.Ticket, string(change), string(add), string(remove), e.Why, s.stamp()))
	if err != nil {
		return CriteriaEdit{}, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// OpenCriteriaEdits are the pending edits, oldest first.
func (s *Store) OpenCriteriaEdits(ctx context.Context) ([]CriteriaEdit, error) {
	return queryAll(ctx, s.db, "list the pending criteria edits", scanCriteriaEdit,
		`SELECT `+criteriaEditColumns+` FROM criteria_edits WHERE closed_at = '' ORDER BY id`)
}

// OpenCriteriaEdit is the pending edit id: an unknown one wraps ErrNotFound,
// a closed one ErrEditClosed.
func (s *Store) OpenCriteriaEdit(ctx context.Context, id int64) (CriteriaEdit, error) {
	what := fmt.Sprintf("get criteria edit %d", id)
	var closed string
	if err := s.db.QueryRowContext(ctx, `SELECT closed_at FROM criteria_edits WHERE id = ?`, id).Scan(&closed); err != nil {
		return CriteriaEdit{}, notFound(err, what)
	}
	if closed != "" {
		return CriteriaEdit{}, fmt.Errorf("%s: %w", what, ErrEditClosed)
	}
	e, err := scanCriteriaEdit(s.db.QueryRowContext(ctx, `SELECT `+criteriaEditColumns+` FROM criteria_edits WHERE id = ?`, id))
	if err != nil {
		return CriteriaEdit{}, notFound(err, what)
	}
	return e, nil
}

// CloseCriteriaEdit closes pending edit id, by whom, failing as
// OpenCriteriaEdit does.
func (s *Store) CloseCriteriaEdit(ctx context.Context, id int64, by string) error {
	what := fmt.Sprintf("close criteria edit %d", id)
	res, err := s.db.ExecContext(ctx, `UPDATE criteria_edits SET closed_at = ?, closed_by = ? WHERE id = ? AND closed_at = ''`,
		s.stamp(), by, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n != 0 {
		return nil
	}
	if _, err := s.OpenCriteriaEdit(ctx, id); err != nil {
		return err
	}
	return fmt.Errorf("%s: %w", what, ErrEditClosed)
}

func scanCriteriaEdit(sc scanner) (CriteriaEdit, error) {
	var e CriteriaEdit
	var add, remove, created string
	if err := sc.Scan(&e.ID, &e.RunID, &e.Ticket, &add, &remove, &e.Why, &created); err != nil {
		return CriteriaEdit{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	if err := errors.Join(json.Unmarshal([]byte(add), &e.Add), json.Unmarshal([]byte(remove), &e.Remove)); err != nil {
		return CriteriaEdit{}, fmt.Errorf("read criteria edit %d: %w", e.ID, err)
	}
	var err error
	e.CreatedAt, err = parseTime(created)
	return e, err
}
