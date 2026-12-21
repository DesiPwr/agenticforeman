package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// EventLeaseWaiting is written when a claim its surface's owner would grant
// is kept waiting, because another ticket holds the surface and it allows
// one holder at a time. Its subject is the claiming ticket and its body a
// leaseWaitBody. The lease stays requested until the conductor grants it.
const EventLeaseWaiting = "lease_waiting"

type leaseWaitBody struct {
	Request int64  `json:"request"`
	Surface string `json:"surface"`
	Holder  string `json:"holder"`
}

// LeaseWait is a claim kept waiting for Holder to release Surface. Reason
// is why its owner would grant it.
type LeaseWait struct {
	Request int64
	Repo    string
	Surface string
	Ticket  string
	Holder  string
	Reason  string
}

// WaitLease keeps a requested lease waiting for holder, with the owner's
// reason, or returns an error wrapping ErrNotFound when the run has no such
// requested lease.
func (s *Store) WaitLease(ctx context.Context, runID, id int64, holder, reason string) error {
	what := fmt.Sprintf("keep lease %d waiting in run %d", id, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var l leaseWaitBody
	var ticket string
	err = tx.QueryRowContext(ctx, `SELECT surface, ticket_key FROM leases WHERE run_id = ? AND id = ? AND state = ?`,
		runID, id, LeaseRequested).Scan(&l.Surface, &ticket)
	if err != nil {
		return notFound(err, what)
	}
	l.Request, l.Holder = id, holder
	body, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	stamp := s.stamp()
	if _, err := tx.ExecContext(ctx, `UPDATE leases SET reason = ?, updated_at = ? WHERE run_id = ? AND id = ?`, reason, stamp, runID, id); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (run_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		runID, EventLeaseWaiting, ticket, string(body), stamp); err != nil {
		return fmt.Errorf("%s: log it: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}

// waitingLeases selects the run's requested leases kept waiting, with the
// holder named by the newest wait.
const waitingLeases = `SELECT id, repo, surface, ticket_key, reason, holder FROM (
	SELECT l.id, l.repo, l.surface, l.ticket_key, l.reason,
	  (SELECT json_extract(e.body, '$.holder') FROM events e
	   WHERE e.run_id = l.run_id AND e.kind = ? AND e.subject = l.ticket_key AND json_extract(e.body, '$.request') = l.id
	   ORDER BY e.id DESC LIMIT 1) AS holder
	FROM leases l WHERE l.run_id = ? AND l.state = ?
) WHERE holder IS NOT NULL`

// WaitingLeases returns the run's claims kept waiting, oldest first. A claim
// waits no more once it is granted or refused.
func (s *Store) WaitingLeases(ctx context.Context, runID int64) ([]LeaseWait, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list waiting leases in run %d", runID), scanLeaseWait,
		waitingLeases+` ORDER BY id`, EventLeaseWaiting, runID, LeaseRequested)
}

func scanLeaseWait(sc scanner) (LeaseWait, error) {
	var w LeaseWait
	err := sc.Scan(&w.Request, &w.Repo, &w.Surface, &w.Ticket, &w.Reason, &w.Holder)
	return w, err //nolint:wrapcheck // the callers wrap
}

// GrantWaitingLease grants a waiting claim once no other ticket holds its
// surface alone. While one does, the error wraps ErrLeaseHeld; a claim that
// does not wait wraps ErrNotFound.
func (s *Store) GrantWaitingLease(ctx context.Context, runID, id int64, reason string) error {
	what := fmt.Sprintf("grant waiting lease %d in run %d", id, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	w, err := scanLeaseWait(tx.QueryRowContext(ctx, waitingLeases+` AND id = ?`, EventLeaseWaiting, runID, LeaseRequested, id))
	if err != nil {
		return notFound(err, what)
	}
	var holder string
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(MIN(l.ticket_key), '') FROM leases l
		 JOIN surfaces sf ON sf.run_id = l.run_id AND sf.repo = l.repo AND sf.name = l.surface
		 WHERE l.run_id = ? AND l.repo = ? AND l.surface = ? AND l.state = ? AND l.ticket_key <> ? AND NOT sf.additive`,
		runID, w.Repo, w.Surface, LeaseGranted, w.Ticket).Scan(&holder)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if holder != "" {
		return fmt.Errorf("%s: %s is held by %s: %w", what, w.Surface, holder, ErrLeaseHeld)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE leases SET state = ?, reason = ?, updated_at = ? WHERE run_id = ? AND id = ?`,
		LeaseGranted, reason, s.stamp(), runID, id); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}
