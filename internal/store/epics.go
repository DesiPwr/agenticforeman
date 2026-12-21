package store

import (
	"context"
	"fmt"
)

// FollowByEpic is the document followed for an epic, the first followed
// when there are several, or an error wrapping ErrNotFound.
func (s *Store) FollowByEpic(ctx context.Context, epic string) (IntakeFollow, error) {
	f, err := scanFollow(s.db.QueryRowContext(ctx, `SELECT `+followColumns+` FROM intake_follows WHERE epic = ? ORDER BY id LIMIT 1`, epic))
	if err != nil {
		return IntakeFollow{}, notFound(err, fmt.Sprintf("get the document followed for epic %s", epic))
	}
	return f, nil
}

// SetFollowAutoApply sets whether a followed document's changes are
// applied without asking.
func (s *Store) SetFollowAutoApply(ctx context.Context, id int64, on bool) error {
	return s.updateFollow(ctx, fmt.Sprintf("set followed document %d to apply changes on its own", id),
		`UPDATE intake_follows SET auto_apply = ? WHERE id = ?`, on, id)
}

// StopFollow stops following a document, saying why.
func (s *Store) StopFollow(ctx context.Context, id int64, reason string) error {
	return s.updateFollow(ctx, fmt.Sprintf("stop following document %d", id),
		`UPDATE intake_follows SET stopped_at = ?, stop_reason = ? WHERE id = ?`, s.stamp(), reason, id)
}

// RestartFollow follows a stopped document again.
func (s *Store) RestartFollow(ctx context.Context, id int64) error {
	return s.updateFollow(ctx, fmt.Sprintf("follow document %d again", id),
		`UPDATE intake_follows SET stopped_at = '', stop_reason = '' WHERE id = ?`, id)
}

// updateFollow runs one update of a follow; an unknown one wraps
// ErrNotFound.
func (s *Store) updateFollow(ctx context.Context, what, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return nil
}
