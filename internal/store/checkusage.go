package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CheckUsage is what an in-stack check was measured to use: the
// cores it kept busy on average and at its peak, and its memory peak in
// bytes.
type CheckUsage struct {
	CoresAvg   float64
	CoresPeak  float64
	MemoryPeak int64
	MeasuredAt time.Time
}

// RecordCheckUsage keeps u as the repo's check's measured use, each figure
// the larger of u's and the one kept, so a quiet run does not lower what
// the check queue plans for. Neither repo nor check is case sensitive.
func (s *Store) RecordCheckUsage(ctx context.Context, repo, check string, u CheckUsage) error {
	repo, check = strings.ToLower(strings.TrimSpace(repo)), strings.TrimSpace(check)
	if repo == "" || check == "" {
		return errors.New("record a check's usage: a repo and a check name are required")
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO check_usage (repo, check_name, cores_avg, cores_peak, memory_peak, measured_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (repo, check_name) DO UPDATE SET
			cores_avg = MAX(check_usage.cores_avg, excluded.cores_avg),
			cores_peak = MAX(check_usage.cores_peak, excluded.cores_peak),
			memory_peak = MAX(check_usage.memory_peak, excluded.memory_peak),
			measured_at = excluded.measured_at`,
		repo, check, u.CoresAvg, u.CoresPeak, u.MemoryPeak, s.stamp()); err != nil {
		return fmt.Errorf("record %s's usage of %s: %w", repo, check, err)
	}
	return nil
}

// CheckUsage is the repo's check's measured use, or an error wrapping
// ErrNotFound when it was never measured.
func (s *Store) CheckUsage(ctx context.Context, repo, check string) (CheckUsage, error) {
	var u CheckUsage
	var at string
	err := s.db.QueryRowContext(ctx,
		`SELECT cores_avg, cores_peak, memory_peak, measured_at FROM check_usage WHERE repo = ? AND check_name = ?`,
		strings.ToLower(strings.TrimSpace(repo)), strings.TrimSpace(check)).Scan(&u.CoresAvg, &u.CoresPeak, &u.MemoryPeak, &at)
	if err != nil {
		return CheckUsage{}, notFound(err, fmt.Sprintf("read %s's usage of %s", repo, check))
	}
	if u.MeasuredAt, err = parseTime(at); err != nil {
		return CheckUsage{}, fmt.Errorf("read %s's usage of %s: %w", repo, check, err)
	}
	return u, nil
}
