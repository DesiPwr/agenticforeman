package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// LeaseStoppedReason is the reason on a lease a stop released while its
// ticket built: the run's own stop, or InterruptRun after a crash, which
// adds why. KeepStoppedLeases gives these back when the run continues.
const LeaseStoppedReason = "afm stopped while the ticket built"

// LeaseKeptReason is the reason on a lease KeepStoppedLeases gave back.
const LeaseKeptReason = "kept across the restart: the ticket held it when afm stopped"

// EventLeaseKept is written for each lease KeepStoppedLeases gives back. Its
// subject is the ticket, and its body "kept <surface> across the restart",
// the surface as the run shows it.
const EventLeaseKept = "lease_kept"

// stoppedLease is a lease a stop released, with whether its surface allows
// several holders and who else holds it now.
type stoppedLease struct {
	repo, surface, other string
	additive             bool
}

// KeepStoppedLeases grants a ticket again, in its run, every lease a stop
// released while it built, and returns the new leases. Without them a ticket
// that was building when afm restarted comes back behind one that wants the
// same surface. A lease the ticket let go of itself is not given
// back, as its last lease on that surface was not released by a stop, and
// neither is one another ticket holds alone now. A lease given back is the
// ticket's last, so a second call gives back nothing.
func (s *Store) KeepStoppedLeases(ctx context.Context, runID int64, ticket string) ([]Lease, error) {
	what := fmt.Sprintf("keep the leases %s held when run %d stopped", ticket, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	stopped, err := stoppedLeases(ctx, tx, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	multi, err := multiRepo(ctx, tx, runID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	now := s.now().UTC()
	var kept []Lease
	for _, sl := range stopped {
		if !sl.additive && sl.other != "" {
			continue
		}
		l := Lease{RunID: runID, Repo: sl.repo, Surface: sl.surface, TicketKey: ticket, State: LeaseGranted,
			Reason: LeaseKeptReason, CreatedAt: now, UpdatedAt: now}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO leases (run_id, repo, surface, ticket_key, state, reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, l.Repo, l.Surface, ticket, LeaseGranted, l.Reason, now.Format(timeLayout), now.Format(timeLayout))
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", what, l.Surface, err)
		}
		if l.ID, err = res.LastInsertId(); err != nil {
			return nil, fmt.Errorf("%s: %s: read id: %w", what, l.Surface, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO events (run_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
			runID, EventLeaseKept, ticket, "kept "+ShowSurface(multi, l.Repo, l.Surface)+" across the restart", now.Format(timeLayout)); err != nil {
			return nil, fmt.Errorf("%s: log %s: %w", what, l.Surface, err)
		}
		kept = append(kept, l)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return kept, nil
}

// stoppedLeases are the surfaces whose last lease granted to ticket in the
// run a stop released.
func stoppedLeases(ctx context.Context, tx *sql.Tx, runID int64, ticket string) ([]stoppedLease, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT l.repo, l.surface, l.reason, COALESCE(sf.additive, 0),
		   COALESCE((SELECT MIN(x.ticket_key) FROM leases x WHERE x.run_id = l.run_id AND x.repo = l.repo AND x.surface = l.surface
		             AND x.state = 'granted' AND x.ticket_key <> l.ticket_key), '')
		 FROM leases l LEFT JOIN surfaces sf ON sf.run_id = l.run_id AND sf.repo = l.repo AND sf.name = l.surface
		 WHERE l.run_id = ? AND l.ticket_key = ? AND l.state = 'released' AND l.id = (
		   SELECT MAX(x.id) FROM leases x WHERE x.run_id = l.run_id AND x.ticket_key = l.ticket_key
		     AND x.repo = l.repo AND x.surface = l.surface AND x.state IN ('granted', 'released'))
		 ORDER BY l.surface, l.repo`, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("list released leases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []stoppedLease
	for rows.Next() {
		var sl stoppedLease
		var reason string
		if err := rows.Scan(&sl.repo, &sl.surface, &reason, &sl.additive, &sl.other); err != nil {
			return nil, fmt.Errorf("list released leases: %w", err)
		}
		if strings.HasPrefix(reason, LeaseStoppedReason) {
			out = append(out, sl)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list released leases: %w", err)
	}
	return out, nil
}
