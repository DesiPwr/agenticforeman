package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrMigrationTaken means another ticket in the run already has the
// migration id, so the DB agent must pick another.
var ErrMigrationTaken = errors.New("migration id already given to another ticket")

// Migration is a migration id or timestamp the DB agent gave a ticket with
// its lease on the migrations surface.
type Migration struct {
	RunID     int64
	Repo      string // ids are kept per repo: each has its own migrations
	ID        string
	TicketKey string
	LeaseID   int64
	CreatedAt time.Time
}

// GrantMigration grants a requested lease and gives its ticket the
// migration id, in one transaction: an id another ticket in the run has in
// the lease's repo returns an error wrapping ErrMigrationTaken and grants
// nothing. A lease
// the run does not have wraps ErrNotFound; one already decided is refused.
func (s *Store) GrantMigration(ctx context.Context, runID, leaseID int64, migration, reason string) error {
	what := fmt.Sprintf("grant lease %d with migration %q in run %d", leaseID, migration, runID)
	if strings.TrimSpace(migration) == "" {
		return fmt.Errorf("%s: a migration id is required", what)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var repo, ticket, state string
	err = tx.QueryRowContext(ctx, `SELECT repo, ticket_key, state FROM leases WHERE run_id = ? AND id = ?`, runID, leaseID).
		Scan(&repo, &ticket, &state)
	if err != nil {
		return notFound(err, what)
	}
	if state != LeaseRequested {
		return fmt.Errorf("%s: the lease is %s, not requested", what, state)
	}
	var holder string
	err = tx.QueryRowContext(ctx, `SELECT ticket_key FROM migration_ids WHERE run_id = ? AND repo = ? AND migration = ?`,
		runID, repo, migration).Scan(&holder)
	if err == nil {
		return fmt.Errorf("%s: %s has it: %w", what, holder, ErrMigrationTaken)
	}
	if err := notFound(err, what); !errors.Is(err, ErrNotFound) {
		return err
	}
	stamp := s.stamp()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO migration_ids (run_id, repo, migration, ticket_key, lease_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		runID, repo, migration, ticket, leaseID, stamp); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE leases SET state = ?, reason = ?, updated_at = ? WHERE run_id = ? AND id = ?`,
		LeaseGranted, reason, stamp, runID, leaseID); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}

// ListMigrations returns the migration ids given in a run, oldest first.
func (s *Store) ListMigrations(ctx context.Context, runID int64) ([]Migration, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list migration ids in run %d", runID), scanMigration,
		`SELECT run_id, repo, migration, ticket_key, lease_id, created_at FROM migration_ids WHERE run_id = ? ORDER BY created_at, lease_id`, runID)
}

func scanMigration(sc scanner) (Migration, error) {
	var m Migration
	var created string
	if err := sc.Scan(&m.RunID, &m.Repo, &m.ID, &m.TicketKey, &m.LeaseID, &created); err != nil {
		return Migration{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	m.CreatedAt, err = parseTime(created)
	return m, err
}
