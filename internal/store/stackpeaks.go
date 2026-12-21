package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// RecordStackPeak keeps bytes as the GitHub repo's measured ticket stack
// peak when it is larger than the one kept. GitHub names are not case
// sensitive, so neither is the repo.
func (s *Store) RecordStackPeak(ctx context.Context, repo string, bytes int64) error {
	what := fmt.Sprintf("record %s's stack peak", repo)
	if strings.TrimSpace(repo) == "" {
		return errors.New("record a stack peak: a repo is required")
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO stack_peaks (repo, peak_bytes, measured_at) VALUES (?, ?, ?)
		ON CONFLICT (repo) DO UPDATE SET peak_bytes = excluded.peak_bytes, measured_at = excluded.measured_at
		WHERE excluded.peak_bytes > stack_peaks.peak_bytes`,
		strings.ToLower(repo), bytes, s.stamp()); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// StackPeak is the repo's largest measured ticket stack, or an error
// wrapping ErrNotFound when none was measured.
func (s *Store) StackPeak(ctx context.Context, repo string) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT peak_bytes FROM stack_peaks WHERE repo = ?`, strings.ToLower(repo)).Scan(&n)
	if err != nil {
		return 0, notFound(err, fmt.Sprintf("read %s's stack peak", repo))
	}
	return n, nil
}
