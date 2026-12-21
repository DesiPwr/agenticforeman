package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// How a ticket relates to a surface in the plan graph. A producer changes the
// surface and writes its contract; a consumer builds against the contract.
const (
	RelProduces = "produces"
	RelConsumes = "consumes"
)

// TicketSurface is one edge of the plan graph: a ticket producing or
// consuming one of the run's surfaces.
type TicketSurface struct {
	RunID     int64
	TicketKey string
	Repo      string // the surface's repo
	Surface   string
	Relation  string
}

// LinkTicketSurface records that a ticket produces or consumes a surface.
// Recording the same edge again does nothing. With no Repo, Surface is a
// reference, and a name alone is the ticket's repo's surface when it has
// one: a ticket may consume another repo's surface, as a web ticket
// consumes the backend's API.
func (s *Store) LinkTicketSurface(ctx context.Context, ts TicketSurface) error {
	what := fmt.Sprintf("link %s to %s (%s) in run %d", ts.TicketKey, ts.Surface, ts.Relation, ts.RunID)
	if ts.Repo != "" {
		repo, err := canonRepo(ctx, s.db, ts.Repo)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		ts.Repo = repo
	} else {
		prefer, err := ticketRepo(ctx, s.db, ts.RunID, ts.TicketKey)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if ts.Repo, ts.Surface, err = resolveSurface(ctx, s.db, ts.RunID, ts.Surface, prefer); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ticket_surfaces (run_id, ticket_key, repo, surface, relation) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		ts.RunID, ts.TicketKey, ts.Repo, ts.Surface, ts.Relation)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// UnlinkTicketSurfaces forgets every surface a ticket produces or consumes,
// as when a person moves it to another repo before approving its plan.
func (s *Store) UnlinkTicketSurfaces(ctx context.Context, runID int64, ticket string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ticket_surfaces WHERE run_id = ? AND ticket_key = ?`, runID, ticket); err != nil {
		return fmt.Errorf("unlink %s's surfaces in run %d: %w", ticket, runID, err)
	}
	return nil
}

func scanString(sc scanner) (string, error) {
	var v string
	err := sc.Scan(&v)
	return v, err //nolint:wrapcheck // queryAll wraps
}

// ConsumersOf returns the tickets consuming a run's surface, by key.
func (s *Store) ConsumersOf(ctx context.Context, runID int64, surface string) ([]string, error) {
	what := fmt.Sprintf("consumers of %s in run %d", surface, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, what, scanString,
		`SELECT ticket_key FROM ticket_surfaces WHERE run_id = ? AND repo = ? AND surface = ? AND relation = 'consumes' ORDER BY ticket_key`,
		runID, sf.repo, sf.name)
}

// UnfrozenConsumed returns the surfaces a ticket consumes that some ticket in
// the plan produces and that have no frozen contract yet, as the run shows
// them (ShowSurface), which is a reference too. A ticket is ready only when
// this is empty. A surface no ticket produces has nobody to write its
// contract, so its consumers build against it as it is on the base branch.
func (s *Store) UnfrozenConsumed(ctx context.Context, runID int64, ticket string) ([]string, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("unfrozen contracts %s consumes in run %d", ticket, runID), scanString,
		`SELECT `+showSurfaceSQL("ts.repo", "ts.surface")+` FROM ticket_surfaces ts
		 LEFT JOIN contracts c ON c.run_id = ts.run_id AND c.repo = ts.repo AND c.surface = ts.surface
		 WHERE ts.run_id = ? AND ts.ticket_key = ? AND ts.relation = 'consumes' AND COALESCE(c.frozen_version, 0) = 0
		   AND EXISTS (SELECT 1 FROM ticket_surfaces p WHERE p.run_id = ts.run_id AND p.repo = ts.repo AND p.surface = ts.surface
		               AND p.relation = 'produces' AND p.ticket_key <> ts.ticket_key)
		 ORDER BY ts.surface, ts.repo`, runID, runID, runID, ticket)
}

// Pause is a consumer held at a contract change: its agent may call nothing
// but the hub until it acknowledges the message carrying the difference.
type Pause struct {
	RunID       int64
	MessageID   int64
	TicketKey   string
	Repo        string // the surface's repo
	Surface     string
	FromVersion int
	ToVersion   int
	Body        string // the message's text
}

// SendPause sends m and records the pause it carries, together, so there is
// never a pause without its message or the other way round. m must be
// blocking: a pause lasts until the agent acknowledges it.
func (s *Store) SendPause(ctx context.Context, p Pause, m Message) (Pause, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Pause{}, fmt.Errorf("%s: %w", pauseWhat(p), err)
	}
	defer func() { _ = tx.Rollback() }()
	if p, err = s.insertPause(ctx, tx, p, m); err != nil {
		return Pause{}, err
	}
	if err := tx.Commit(); err != nil {
		return Pause{}, fmt.Errorf("%s: commit: %w", pauseWhat(p), err)
	}
	return p, nil
}

func pauseWhat(p Pause) string {
	return fmt.Sprintf("pause %s for %s v%d in run %d", p.TicketKey, p.Surface, p.ToVersion, p.RunID)
}

// insertPause writes m and the pause it carries in tx.
func (s *Store) insertPause(ctx context.Context, tx *sql.Tx, p Pause, m Message) (Pause, error) {
	what := pauseWhat(p)
	if m.Kind != KindBlocking {
		return Pause{}, fmt.Errorf("%s: the message is %s, not blocking", what, m.Kind)
	}
	if p.Repo == "" {
		var err error
		if p.Repo, p.Surface, err = resolveSurface(ctx, tx, p.RunID, p.Surface, ""); err != nil {
			return Pause{}, fmt.Errorf("%s: %w", what, err)
		}
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages (run_id, sender, recipient, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.RunID, m.From, m.To, m.Kind, m.Body, s.stamp())
	if err != nil {
		return Pause{}, fmt.Errorf("%s: %w", what, err)
	}
	if p.MessageID, err = res.LastInsertId(); err != nil {
		return Pause{}, fmt.Errorf("%s: read id: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO contract_pauses (run_id, message_id, ticket_key, repo, surface, from_version, to_version) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.RunID, p.MessageID, p.TicketKey, p.Repo, p.Surface, p.FromVersion, p.ToVersion); err != nil {
		return Pause{}, fmt.Errorf("%s: %w", what, err)
	}
	p.Body = m.Body
	return p, nil
}

// OpenPauses returns a ticket's pauses whose message is not acknowledged yet,
// oldest first.
func (s *Store) OpenPauses(ctx context.Context, runID int64, ticket string) ([]Pause, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("open pauses of %s in run %d", ticket, runID), scanPause,
		`SELECT p.run_id, p.message_id, p.ticket_key, p.repo, p.surface, p.from_version, p.to_version, m.body
		 FROM contract_pauses p JOIN messages m ON m.id = p.message_id AND m.run_id = p.run_id
		 WHERE p.run_id = ? AND p.ticket_key = ? AND m.read_at = '' ORDER BY p.message_id`, runID, ticket)
}

func scanPause(sc scanner) (Pause, error) {
	var p Pause
	err := sc.Scan(&p.RunID, &p.MessageID, &p.TicketKey, &p.Repo, &p.Surface, &p.FromVersion, &p.ToVersion, &p.Body)
	return p, err //nolint:wrapcheck // queryAll wraps
}

// TouchLease records an edit under one of a run's leases, which keeps it from
// expiring as idle.
func (s *Store) TouchLease(ctx context.Context, runID, id int64) error {
	return execOne(ctx, s.db, fmt.Sprintf("touch lease %d in run %d", id, runID),
		`UPDATE leases SET updated_at = ? WHERE run_id = ? AND id = ?`, s.stamp(), runID, id)
}

// ReleaseTicketLeases releases every lease a ticket holds, as when it leaves
// building, and returns how many it released.
func (s *Store) ReleaseTicketLeases(ctx context.Context, runID int64, ticket, reason string) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE leases SET state = 'released', reason = ?, updated_at = ? WHERE run_id = ? AND ticket_key = ? AND state = 'granted'`,
		reason, s.stamp(), runID, ticket)
	if err != nil {
		return 0, fmt.Errorf("release leases of %s in run %d: %w", ticket, runID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("release leases of %s in run %d: %w", ticket, runID, err)
	}
	return int(n), nil
}

// ExpireIdleLeases releases the run's granted leases with no grant or edit
// since idleSince, and returns them as they were before. A lease whose ticket
// is building never expires: its builder can change files from the shell,
// which no hook sees, so idleness proves nothing until it leaves building and
// ReleaseTicketLeases ends the lease.
func (s *Store) ExpireIdleLeases(ctx context.Context, runID int64, idleSince time.Time) ([]Lease, error) {
	what := fmt.Sprintf("expire idle leases in run %d", runID)
	cutoff := idleSince.UTC().Format(timeLayout)
	idle, err := queryAll(ctx, s.db, what, scanLease,
		`SELECT `+leaseColumns+`
		 FROM leases l WHERE run_id = ? AND state = 'granted' AND updated_at < ?
		   AND NOT EXISTS (SELECT 1 FROM tickets t WHERE t.run_id = l.run_id AND t.key = l.ticket_key AND t.state = ?)
		 ORDER BY id`, runID, cutoff, TicketBuilding)
	if err != nil {
		return nil, err
	}
	var expired []Lease
	var errs []error
	for _, l := range idle {
		reason := "expired: no edit since " + l.UpdatedAt.Format(time.RFC3339)
		// Only a lease still granted and still idle is released, in case an
		// edit touched it or its ticket started building since the read.
		err := execOne(ctx, s.db, fmt.Sprintf("%s: lease %d", what, l.ID),
			`UPDATE leases SET state = 'released', reason = ?, updated_at = ?
			 WHERE run_id = ? AND id = ? AND state = 'granted' AND updated_at < ?
			   AND NOT EXISTS (SELECT 1 FROM tickets t WHERE t.run_id = leases.run_id AND t.key = leases.ticket_key AND t.state = ?)`,
			reason, s.stamp(), runID, l.ID, cutoff, TicketBuilding)
		switch {
		case err == nil:
			expired = append(expired, l)
		case !errors.Is(err, ErrNotFound):
			errs = append(errs, err)
		}
	}
	return expired, errors.Join(errs...)
}
