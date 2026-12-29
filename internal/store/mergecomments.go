package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// SaidComment is a comment a ticket had when its merge was recorded.
type SaidComment struct {
	Author string `json:"author,omitempty"`
	Body   string `json:"body"`
}

// SaveMergeComments keeps the comments ticket key had when the merge of its
// pull request pr was recorded, by run runID. The first kept stays: a later
// reading may hold what was said since the merge.
func (s *Store) SaveMergeComments(ctx context.Context, runID int64, key string, pr int, said []SaidComment) error {
	what := fmt.Sprintf("keep %s's comments at the merge of pull request %d", key, pr)
	body, err := json.Marshal(said)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO merge_comments (run_id, ticket_key, pr, comments, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (ticket_key, pr) DO NOTHING`,
		runID, key, pr, string(body), s.stamp()); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// MergeComments are the comments SaveMergeComments kept for key's pull
// request pr. Its error wraps ErrNotFound when none were.
func (s *Store) MergeComments(ctx context.Context, key string, pr int) ([]SaidComment, error) {
	what := fmt.Sprintf("read %s's comments at the merge of pull request %d", key, pr)
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT comments FROM merge_comments WHERE ticket_key = ? AND pr = ?`, key, pr).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var said []SaidComment
	if err := json.Unmarshal([]byte(body), &said); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return said, nil
}
