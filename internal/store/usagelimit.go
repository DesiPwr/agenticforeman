package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// DefaultUsageLimit is the server's plan usage limit until the operator sets
// one: the same 80% as capacity.DefaultUsageMax.
const DefaultUsageLimit = 0.8

// UsageLimit is the plan usage limit, 0 to 1, placement and every run hold
// machines to: the kept setting, or DefaultUsageLimit.
func (s *Store) UsageLimit(ctx context.Context) (float64, error) {
	var v float64
	err := s.db.QueryRowContext(ctx, `SELECT usage_limit FROM server_settings WHERE id = 1`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultUsageLimit, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the plan usage limit: %w", err)
	}
	return v, nil
}

// SetUsageLimit keeps v as the plan usage limit: above 0 and at most 1.
func (s *Store) SetUsageLimit(ctx context.Context, v float64) error {
	if v <= 0 || v > 1 {
		return fmt.Errorf("keep the plan usage limit: it is above 0 and at most 1, not %v", v)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO server_settings (id, usage_limit) VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET usage_limit = excluded.usage_limit`, v); err != nil {
		return fmt.Errorf("keep the plan usage limit: %w", err)
	}
	return nil
}
