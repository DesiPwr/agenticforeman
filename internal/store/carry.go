package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// heldLease is a lease a ticket held in an earlier run, with that run and
// the migration id that came with it, if any.
type heldLease struct {
	id        int64
	run       int64
	repo      string
	surface   string
	migration string
}

// carryInTx gives a ticket back, in runID, the leases and migration ids it
// was granted in earlier runs of the repo it is in, the latest on each
// surface, from any run that did not leave it done. Its branch already
// changes those surfaces: without them a re-planned or retried ticket's push
// is refused for lack of a lease, and the DB
// agent, seeing the ticket's id from the last run, refers it to a grant this
// run does not have. A lease is carried only when this
// run has the surface, the ticket holds no lease on it yet, it was not
// carried already and no other ticket has its migration id. When another
// ticket holds one alone, and beside does not allow both, nothing is carried
// and the error is a *LeaseHeldError naming it: the ticket waits rather than
// start without it.
func (s *Store) carryInTx(ctx context.Context, tx *sql.Tx, runID int64, ticket string, beside Beside) ([]Lease, error) {
	// A lease is on its ticket's repo's surface, and the runs it is carried
	// from had the ticket in the same repo, so it is carried to that repo's
	// surface of the same name.
	repo, err := ticketRepo(ctx, tx, runID, ticket)
	if err != nil {
		return nil, err
	}
	held, err := earlierLeases(ctx, tx, runID, ticket, repo)
	if err != nil {
		return nil, err
	}
	multi, err := multiRepo(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	var carried []Lease
	for _, h := range held {
		h.repo = repo
		ok, hs, err := carriable(ctx, tx, runID, ticket, h)
		if err != nil {
			return nil, fmt.Errorf("carry lease %d on %s: %w", h.id, h.surface, err)
		}
		if !ok {
			continue
		}
		if o := hs.blocking(multi, h, beside); o != "" {
			return nil, &LeaseHeldError{What: fmt.Sprintf("carry over to %s in run %d the surfaces it was granted in earlier runs", ticket, runID),
				Surface: SurfaceRef(repo, h.surface), Holder: o, CarriedRun: h.run}
		}
		l, err := s.carryOne(ctx, tx, runID, ticket, h)
		if err != nil {
			return nil, err
		}
		carried = append(carried, l)
	}
	return carried, nil
}

// carryOne grants h again in runID, naming its run and request, with its
// migration id.
func (s *Store) carryOne(ctx context.Context, tx *sql.Tx, runID int64, ticket string, h heldLease) (Lease, error) {
	reason := fmt.Sprintf("carried from run %d, where request %d granted it", h.run, h.id)
	if h.migration != "" {
		reason += " with migration " + h.migration
	}
	l, err := s.grantInTx(ctx, tx, Lease{RunID: runID, Repo: h.repo, Surface: h.surface, TicketKey: ticket, Reason: reason, CarriedRun: h.run, CarriedFrom: h.id})
	if err != nil || h.migration == "" {
		return l, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO migration_ids (run_id, repo, migration, ticket_key, lease_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		runID, h.repo, h.migration, ticket, l.ID, l.CreatedAt.Format(timeLayout)); err != nil {
		return Lease{}, fmt.Errorf("carry migration %s: %w", h.migration, err)
	}
	return l, nil
}

// earlierLeases are the ticket's last granted lease on each surface across
// the runs before runID that had it in repo and did not leave it done,
// whether still granted or released since, as leaving building releases it.
func earlierLeases(ctx context.Context, tx *sql.Tx, runID int64, ticket, repo string) ([]heldLease, error) {
	what := fmt.Sprintf("list the leases %s was granted before run %d", ticket, runID)
	rows, err := tx.QueryContext(ctx,
		`SELECT l.id, l.run_id, l.surface, COALESCE(m.migration, '')
		 FROM leases l JOIN tickets t ON t.run_id = l.run_id AND t.key = l.ticket_key
		   LEFT JOIN migration_ids m ON m.run_id = l.run_id AND m.lease_id = l.id
		 WHERE l.ticket_key = ? AND l.run_id < ? AND l.state IN ('granted', 'released')
		   AND t.state <> 'done' AND t.repo = ? COLLATE NOCASE
		   AND l.id = (
		     SELECT MAX(x.id) FROM leases x JOIN tickets y ON y.run_id = x.run_id AND y.key = x.ticket_key
		     WHERE x.ticket_key = l.ticket_key AND x.surface = l.surface AND x.run_id < ? AND x.state IN ('granted', 'released')
		       AND y.state <> 'done' AND y.repo = ? COLLATE NOCASE)
		 ORDER BY l.surface`, ticket, runID, repo, runID, repo)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var out []heldLease
	for rows.Next() {
		var h heldLease
		if err := rows.Scan(&h.id, &h.run, &h.surface, &h.migration); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// holders is who else holds a surface in a run, and whether it allows
// several holders.
type holders struct {
	additive bool
	others   []string // other tickets holding a granted lease, in key order
}

// blocking is the first holder keeping the ticket off h's surface: none
// when it allows several holders, and none beside allows.
func (hs holders) blocking(multi bool, h heldLease, beside Beside) string {
	if hs.additive {
		return ""
	}
	for _, o := range hs.others {
		if beside == nil || !beside(ShowSurface(multi, h.repo, h.surface), o) {
			return o
		}
	}
	return ""
}

// carriable reports whether h may be granted again to ticket in runID, and
// who else holds its surface there.
func carriable(ctx context.Context, tx *sql.Tx, runID int64, ticket string, h heldLease) (bool, holders, error) {
	var hs holders
	err := tx.QueryRowContext(ctx, `SELECT additive FROM surfaces WHERE run_id = ? AND repo = ? AND name = ?`,
		runID, h.repo, h.surface).Scan(&hs.additive)
	if errors.Is(err, sql.ErrNoRows) {
		return false, hs, nil
	}
	if err != nil {
		return false, hs, fmt.Errorf("read surface: %w", err)
	}
	var skip bool
	err = tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM leases WHERE run_id = ? AND carried_from = ?)
		     OR EXISTS (SELECT 1 FROM leases WHERE run_id = ? AND repo = ? AND surface = ? AND state = 'granted' AND ticket_key = ?)
		     OR EXISTS (SELECT 1 FROM migration_ids WHERE run_id = ? AND repo = ? AND migration = ? AND ? <> '')`,
		runID, h.id, runID, h.repo, h.surface, ticket, runID, h.repo, h.migration, h.migration).Scan(&skip)
	if err != nil {
		return false, hs, fmt.Errorf("check holders: %w", err)
	}
	if skip {
		return false, hs, nil
	}
	if hs.others, err = otherHolders(ctx, tx, runID, ticket, h); err != nil {
		return false, hs, err
	}
	return true, hs, nil
}

// otherHolders are the tickets other than ticket holding a granted lease on
// h's surface in runID, in key order.
func otherHolders(ctx context.Context, tx *sql.Tx, runID int64, ticket string, h heldLease) ([]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT DISTINCT ticket_key FROM leases WHERE run_id = ? AND repo = ? AND surface = ? AND state = 'granted' AND ticket_key <> ?
		 ORDER BY ticket_key`, runID, h.repo, h.surface, ticket)
	if err != nil {
		return nil, fmt.Errorf("list holders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("list holders: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list holders: %w", err)
	}
	return out, nil
}
