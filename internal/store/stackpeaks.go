package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// stackSettles is how long a stack's peak must have stood before the
	// stack counts as one of the settled ones: a stack just started reads
	// far under what it will take.
	stackSettles = 6 * time.Hour
	// stacksPlanned is how many settled stacks are planned for, so an
	// unusual one is forgotten after as many newer ones.
	stacksPlanned = 10
)

// RecordStackPeak keeps bytes as the peak of one ticket stack of the GitHub
// repo, when it is larger than the one kept for that stack. GitHub names are
// not case sensitive, so neither is the repo.
func (s *Store) RecordStackPeak(ctx context.Context, repo, stack string, bytes int64) error {
	if strings.TrimSpace(repo) == "" || strings.TrimSpace(stack) == "" {
		return errors.New("record a stack peak: a repo and a stack are required")
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO stack_peaks (repo, stack, peak_bytes, measured_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (repo, stack) DO UPDATE SET peak_bytes = excluded.peak_bytes, measured_at = excluded.measured_at
		WHERE excluded.peak_bytes > stack_peaks.peak_bytes`,
		strings.ToLower(repo), stack, bytes, s.stamp()); err != nil {
		return fmt.Errorf("record %s's stack peak: %w", repo, err)
	}
	return nil
}

// StackPeak is the peak to plan a ticket stack of the repo for, or an error
// wrapping ErrNotFound when none was measured: the largest of the stacks
// whose peak is still new and the latest settled ones. A larger stack so
// counts at once, and an unusual one only until enough newer stacks have had
// time to show theirs. With nothing measured lately the last ones still hold.
func (s *Store) StackPeak(ctx context.Context, repo string) (int64, error) {
	what := fmt.Sprintf("read %s's stack peak", repo)
	repo = strings.ToLower(repo)
	settled := s.now().UTC().Add(-stackSettles).Format(timeLayout)
	var n sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX(peak_bytes) FROM (
			SELECT peak_bytes FROM stack_peaks WHERE repo = ? AND measured_at > ?
			UNION ALL
			SELECT peak_bytes FROM (SELECT peak_bytes FROM stack_peaks WHERE repo = ? AND measured_at <= ?
				ORDER BY measured_at DESC LIMIT ?))`,
		repo, settled, repo, settled, stacksPlanned).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	if !n.Valid {
		return 0, notFound(sql.ErrNoRows, what)
	}
	return n.Int64, nil
}
