package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrLeaseHeld means a surface allowing one holder is held by another
// ticket, so a grant must wait for its release.
var ErrLeaseHeld = errors.New("lease held by another ticket")

// LeaseHeldError is a grant that waits for Surface, as the run shows it,
// which Holder holds; it wraps ErrLeaseHeld. What is the grant tried.
// CarriedRun is the earlier run that granted the ticket Surface when the
// grant carries it over, 0 for a surface the plan says it
// produces.
type LeaseHeldError struct {
	What       string
	Surface    string
	Holder     string
	CarriedRun int64
}

func (e *LeaseHeldError) Error() string {
	return fmt.Sprintf("%s: %s is held by %s: %v", e.What, e.Surface, e.Holder, ErrLeaseHeld)
}

func (e *LeaseHeldError) Unwrap() error { return ErrLeaseHeld }

// Waits is why the ticket waits. A carried surface names itself, the run
// that granted it and its holder, as its branch already changes it: without
// the lease the push would be refused.
func (e *LeaseHeldError) Waits() string {
	if e.CarriedRun == 0 {
		return "waits for a surface it produces"
	}
	return fmt.Sprintf("waits for the surface %s, granted to it in run %d, which %s holds and cannot share",
		e.Surface, e.CarriedRun, e.Holder)
}

// EventLeaseGranted is the event a lease granted by the approved plan writes.
// Its subject is the surface as the run shows it (ShowSurface).
const EventLeaseGranted = "lease_granted"

// PlanGrantReason is the reason recorded on a lease the plan granted.
const PlanGrantReason = "granted by the approved plan: the ticket produces this surface"

// producedSurface is a surface a ticket produces, with whether it allows
// several holders and who holds it now apart from the ticket.
type producedSurface struct {
	repo     string
	name     string
	additive bool
	mine     bool     // the ticket already holds a granted lease on it
	others   []string // the other tickets holding a granted lease, in key order
}

// Beside reports whether a ticket may hold surface, as the run shows it
// (ShowSurface), beside holder although it allows one holder: the plan
// classes their overlap there additive. Nil allows none.
type Beside func(surface, holder string) bool

// heldBy is the first other ticket keeping the ticket off p: none on a
// surface allowing several holders, and none beside allows.
func (p producedSurface) heldBy(multi bool, beside Beside) string {
	if p.additive {
		return ""
	}
	for _, o := range p.others {
		if beside == nil || !beside(ShowSurface(multi, p.repo, p.name), o) {
			return o
		}
	}
	return ""
}

// firstHeld is the first of produced another ticket keeps the ticket off,
// as an error wrapping ErrLeaseHeld, or nil when none is.
func firstHeld(ctx context.Context, tx *sql.Tx, runID int64, what string, produced []producedSurface, beside Beside) error {
	multi, err := multiRepo(ctx, tx, runID)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for _, p := range produced {
		if h := p.heldBy(multi, beside); h != "" {
			return &LeaseHeldError{What: what, Surface: SurfaceRef(p.repo, p.name), Holder: h}
		}
	}
	return nil
}

// GrantProducedLeases grants a ticket a lease on every surface the plan graph
// says it produces and does not hold yet, recording each grant as an event,
// and returns the new leases. The plan already decided these, so no architect
// is asked. If another ticket holds a surface that allows one holder, nothing
// is granted and the error wraps ErrLeaseHeld: the ticket waits rather than
// sitting on some of its surfaces. A ticket held or stalled in an earlier run
// of the repo first gets back the leases and migration ids it held there
// (carryInTx), which come first in the leases returned.
func (s *Store) GrantProducedLeases(ctx context.Context, runID int64, ticket string) ([]Lease, error) {
	return s.GrantProducedLeasesBeside(ctx, runID, ticket, nil)
}

// GrantProducedLeasesBeside is GrantProducedLeases where a holder beside
// allows does not keep the ticket off a surface allowing one holder: both
// hold it, as the plan classes their overlap there additive.
func (s *Store) GrantProducedLeasesBeside(ctx context.Context, runID int64, ticket string, beside Beside) ([]Lease, error) {
	what := fmt.Sprintf("grant %s its produced surfaces in run %d", ticket, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	granted, err := s.carryInTx(ctx, tx, runID, ticket, beside)
	if held := (*LeaseHeldError)(nil); errors.As(err, &held) {
		return nil, err // it says what it tried
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	produced, err := producedBy(ctx, tx, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := firstHeld(ctx, tx, runID, what, produced, beside); err != nil {
		return nil, err
	}
	for _, p := range produced {
		if p.mine {
			continue
		}
		l, err := s.grantInTx(ctx, tx, Lease{RunID: runID, Repo: p.repo, Surface: p.name, TicketKey: ticket, Reason: PlanGrantReason})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		granted = append(granted, l)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return granted, nil
}

// FixGrantReason is the reason recorded on a lease a fix round took because
// its push touches the surface.
const FixGrantReason = "granted for a fix round: its push changes files in this surface the ticket produces"

// GrantProducedLeasesOn grants a ticket a lease on each of the named
// surfaces it produces and does not hold yet, as GrantProducedLeases does
// for all of them: a fix round on an open pull request leases only
// the surfaces its push touches. A named surface the ticket does not produce
// is skipped; the push check judges it. If another ticket holds one that
// allows one holder, and beside does not allow, nothing is granted and the
// error wraps ErrLeaseHeld.
func (s *Store) GrantProducedLeasesOn(ctx context.Context, runID int64, ticket string, names []string, beside Beside) ([]Lease, error) {
	what := fmt.Sprintf("grant %s the surfaces its fix touches in run %d", ticket, runID)
	if len(names) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	produced, err := producedBy(ctx, tx, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	produced = slices.DeleteFunc(produced, func(p producedSurface) bool { return !slices.Contains(names, p.name) })
	if err := firstHeld(ctx, tx, runID, what, produced, beside); err != nil {
		return nil, err
	}
	var granted []Lease
	for _, p := range produced {
		if p.mine {
			continue
		}
		l, err := s.grantInTx(ctx, tx, Lease{RunID: runID, Repo: p.repo, Surface: p.name, TicketKey: ticket, Reason: FixGrantReason})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		granted = append(granted, l)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return granted, nil
}

// PushGrantReason is the reason recorded on a lease a ticket took before it
// published because its push changes files in a surface its plan does not
// give it.
const PushGrantReason = "granted before a push: it changes files in this surface, which the ticket's plan does not give it"

// GrantPushLeases grants a ticket a lease on each of the named surfaces of
// its repo it does not hold yet, whether its plan gives it them or not: a
// push changing a file in a free surface outside the plan, as one
// reformatting a file the base carries unformatted does, takes the surface
// rather than stalling for a person. A name that is not one of the repo's
// surfaces is skipped. If another ticket holds one that allows one holder,
// and beside does not allow, nothing is granted and the error wraps
// ErrLeaseHeld.
func (s *Store) GrantPushLeases(ctx context.Context, runID int64, ticket string, names []string, beside Beside) ([]Lease, error) {
	what := fmt.Sprintf("grant %s the surfaces its push touches in run %d", ticket, runID)
	if len(names) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	repo, err := ticketRepo(ctx, tx, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	touched, err := surfacesOf(ctx, tx, runID, repo, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	touched = slices.DeleteFunc(touched, func(p producedSurface) bool { return !slices.Contains(names, p.name) })
	if err := firstHeld(ctx, tx, runID, what, touched, beside); err != nil {
		return nil, err
	}
	var granted []Lease
	for _, p := range touched {
		if p.mine {
			continue
		}
		l, err := s.grantInTx(ctx, tx, Lease{RunID: runID, Repo: p.repo, Surface: p.name, TicketKey: ticket, Reason: PushGrantReason})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		granted = append(granted, l)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return granted, nil
}

// ProducedSurfaces lists the surfaces a ticket produces in a run, by name.
func (s *Store) ProducedSurfaces(ctx context.Context, runID int64, ticket string) ([]TicketSurface, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT repo, surface FROM ticket_surfaces WHERE run_id = ? AND ticket_key = ? AND relation = 'produces' ORDER BY surface, repo`,
		runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("list surfaces %s produces in run %d: %w", ticket, runID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []TicketSurface
	for rows.Next() {
		ts := TicketSurface{RunID: runID, TicketKey: ticket, Relation: RelProduces}
		if err := rows.Scan(&ts.Repo, &ts.Surface); err != nil {
			return nil, fmt.Errorf("list surfaces %s produces in run %d: %w", ticket, runID, err)
		}
		out = append(out, ts)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list surfaces %s produces in run %d: %w", ticket, runID, err)
	}
	return out, nil
}

// heldSQL selects a surface sf's repo and name, whether it allows several
// holders, whether the ticket (the first two arguments) holds it and who
// else does, as producedSurface has them.
const heldSQL = `SELECT sf.repo, sf.name, sf.additive,
	   EXISTS (SELECT 1 FROM leases l WHERE l.run_id = sf.run_id AND l.repo = sf.repo AND l.surface = sf.name
	           AND l.state = 'granted' AND l.ticket_key = ?),
	   COALESCE((SELECT GROUP_CONCAT(DISTINCT l.ticket_key) FROM leases l WHERE l.run_id = sf.run_id AND l.repo = sf.repo AND l.surface = sf.name
	             AND l.state = 'granted' AND l.ticket_key <> ?), '')`

func producedBy(ctx context.Context, tx *sql.Tx, runID int64, ticket string) ([]producedSurface, error) {
	return heldSurfaces(ctx, tx, "list produced surfaces", heldSQL+`
		 FROM ticket_surfaces ts JOIN surfaces sf ON sf.run_id = ts.run_id AND sf.repo = ts.repo AND sf.name = ts.surface
		 WHERE ts.run_id = ? AND ts.ticket_key = ? AND ts.relation = 'produces'
		 ORDER BY sf.name, sf.repo`, ticket, ticket, runID, ticket)
}

// surfacesOf is every surface of repo in a run, as producedBy has those a
// ticket produces.
func surfacesOf(ctx context.Context, tx *sql.Tx, runID int64, repo, ticket string) ([]producedSurface, error) {
	return heldSurfaces(ctx, tx, "list the surfaces of "+repo, heldSQL+`
		 FROM surfaces sf WHERE sf.run_id = ? AND sf.repo = ?
		 ORDER BY sf.name`, ticket, ticket, runID, repo)
}

func heldSurfaces(ctx context.Context, tx *sql.Tx, what, query string, args ...any) ([]producedSurface, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var out []producedSurface
	for rows.Next() {
		var p producedSurface
		var others string
		if err := rows.Scan(&p.repo, &p.name, &p.additive, &p.mine, &others); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if others != "" {
			p.others = strings.Split(others, ",")
			slices.Sort(p.others)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// grantInTx inserts l as granted, by the plan or carried from an earlier
// run, and logs the grant.
func (s *Store) grantInTx(ctx context.Context, tx *sql.Tx, l Lease) (Lease, error) {
	now := s.now().UTC()
	stamp := now.Format(timeLayout)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO leases (run_id, repo, surface, ticket_key, state, reason, created_at, updated_at, carried_run, carried_from)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.RunID, l.Repo, l.Surface, l.TicketKey, LeaseGranted, l.Reason, stamp, stamp, l.CarriedRun, l.CarriedFrom)
	if err != nil {
		return Lease{}, fmt.Errorf("lease %s: %w", l.Surface, err)
	}
	if l.ID, err = res.LastInsertId(); err != nil {
		return Lease{}, fmt.Errorf("lease %s: read id: %w", l.Surface, err)
	}
	l.State, l.CreatedAt, l.UpdatedAt = LeaseGranted, now, now
	ev := map[string]any{"lease": l.ID, "ticket": l.TicketKey, "by": "plan"}
	if l.Reason == PushGrantReason {
		ev["by"] = "publish"
	}
	if l.CarriedFrom != 0 {
		ev["by"], ev["from_run"], ev["from_request"] = "carried", l.CarriedRun, l.CarriedFrom
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return Lease{}, fmt.Errorf("encode %s event: %w", EventLeaseGranted, err)
	}
	multi, err := multiRepo(ctx, tx, l.RunID)
	if err != nil {
		return Lease{}, fmt.Errorf("log grant of %s: %w", l.Surface, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (run_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		l.RunID, EventLeaseGranted, ShowSurface(multi, l.Repo, l.Surface), string(body), stamp); err != nil {
		return Lease{}, fmt.Errorf("log grant of %s: %w", l.Surface, err)
	}
	return l, nil
}
