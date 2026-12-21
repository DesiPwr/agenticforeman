package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Surface is code or schema more than one ticket may touch, as the run's
// surface map names it. Additive surfaces allow several lease holders.
type Surface struct {
	RunID    int64
	Repo     string // the repo it is in, owner/name; its run's repo when saved empty
	Name     string
	Paths    []string
	Contract string // path of the contract file in the repo
	Owner    string // the role that grants leases, empty for the architect
	Additive bool
}

// Lease states. A lease starts requested and is then granted or refused; a
// granted lease is released when the ticket is done with the surface.
const (
	LeaseRequested = "requested"
	LeaseGranted   = "granted"
	LeaseRefused   = "refused"
	LeaseReleased  = "released"
)

// Lease is one ticket's right to edit inside a surface.
type Lease struct {
	ID        int64
	RunID     int64
	Repo      string // the surface's repo, which is the ticket's
	Surface   string
	TicketKey string
	State     string
	Reason    string
	CreatedAt time.Time
	UpdatedAt time.Time
	// CarriedRun and CarriedFrom name the earlier run and the lease there
	// this one was carried from; zero for a lease first granted in its run.
	CarriedRun  int64
	CarriedFrom int64
}

const leaseColumns = `id, run_id, repo, surface, ticket_key, state, reason, created_at, updated_at, carried_run, carried_from`

// SaveSurface inserts the surface or, if the run already has that name in
// its repo, replaces its fields. An empty Repo is the run's repo. The run
// must exist.
func (s *Store) SaveSurface(ctx context.Context, sf Surface) error {
	what := fmt.Sprintf("save surface %s in run %d", SurfaceRef(sf.Repo, sf.Name), sf.RunID)
	paths, err := json.Marshal(sf.Paths)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if sf.Repo, err = canonRepo(ctx, s.db, sf.Repo); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO surfaces (run_id, repo, name, paths, contract, owner, additive)
		 VALUES (?, CASE WHEN ? <> '' THEN ? ELSE COALESCE((SELECT repo FROM runs WHERE id = ?), '') END, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, repo, name) DO UPDATE SET
		   paths = excluded.paths, contract = excluded.contract,
		   owner = excluded.owner, additive = excluded.additive`,
		sf.RunID, sf.Repo, sf.Repo, sf.RunID, sf.Name, string(paths), sf.Contract, sf.Owner, sf.Additive)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// surfaceColumns are a surface's columns, from a table aliased sf.
const surfaceColumns = `sf.run_id, sf.repo, sf.name, sf.paths, sf.contract, sf.owner, sf.additive`

// ListSurfaces returns a run's surfaces ordered by name, then repo.
func (s *Store) ListSurfaces(ctx context.Context, runID int64) ([]Surface, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list surfaces in run %d", runID), scanSurface,
		`SELECT `+surfaceColumns+` FROM surfaces sf WHERE sf.run_id = ? ORDER BY sf.name, sf.repo`, runID)
}

func scanSurface(sc scanner) (Surface, error) {
	var sf Surface
	var paths string
	if err := sc.Scan(&sf.RunID, &sf.Repo, &sf.Name, &paths, &sf.Contract, &sf.Owner, &sf.Additive); err != nil {
		return Surface{}, err //nolint:wrapcheck // queryAll wraps
	}
	if err := json.Unmarshal([]byte(paths), &sf.Paths); err != nil {
		return Surface{}, fmt.Errorf("surface %s paths: %w", sf.Name, err)
	}
	return sf, nil
}

// RequestLease stores a lease request for one of the run's surfaces and
// returns it. The surface is one of the ticket's repo: a ticket edits only
// its own repo, so a Repo or a repo:name reference naming another repo is
// refused. A surface the run does not have is refused by the schema.
func (s *Store) RequestLease(ctx context.Context, l Lease) (Lease, error) {
	what := fmt.Sprintf("request lease on %s in run %d", l.Surface, l.RunID)
	repo, err := ticketRepo(ctx, s.db, l.RunID, l.TicketKey)
	if err != nil {
		return Lease{}, fmt.Errorf("%s: %w", what, err)
	}
	if l.Repo != "" && l.Repo != repo {
		return Lease{}, fmt.Errorf("%s: %s is built in %s, so it holds no lease in %s", what, l.TicketKey, repo, l.Repo)
	}
	r, name, err := resolveSurface(ctx, s.db, l.RunID, l.Surface, repo)
	if err != nil {
		return Lease{}, fmt.Errorf("%s: %w", what, err)
	}
	if r != repo {
		return Lease{}, fmt.Errorf("%s: %s is a surface of %s, and %s is built in %s", what, l.Surface, r, l.TicketKey, repo)
	}
	l.Repo, l.Surface = repo, name
	now := s.now().UTC()
	stamp := now.Format(timeLayout)
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO leases (run_id, repo, surface, ticket_key, state, reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		l.RunID, l.Repo, l.Surface, l.TicketKey, LeaseRequested, l.Reason, stamp, stamp)
	if err != nil {
		return Lease{}, err
	}
	l.ID, l.State, l.CreatedAt, l.UpdatedAt = id, LeaseRequested, now, now
	return l, nil
}

// SetLeaseState records a decision on, or the release of, one of a run's
// leases, or returns an error wrapping ErrNotFound when the run has no such
// lease.
func (s *Store) SetLeaseState(ctx context.Context, runID, id int64, state, reason string) error {
	return execOne(ctx, s.db, fmt.Sprintf("set lease %d to %s in run %d", id, state, runID),
		`UPDATE leases SET state = ?, reason = ?, updated_at = ? WHERE run_id = ? AND id = ?`,
		state, reason, s.stamp(), runID, id)
}

// ListLeases returns a run's leases in the order they were requested.
func (s *Store) ListLeases(ctx context.Context, runID int64) ([]Lease, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list leases in run %d", runID), scanLease,
		`SELECT `+leaseColumns+`
		 FROM leases WHERE run_id = ? ORDER BY id`, runID)
}

func scanLease(sc scanner) (Lease, error) {
	var l Lease
	var created, updated string
	if err := sc.Scan(&l.ID, &l.RunID, &l.Repo, &l.Surface, &l.TicketKey, &l.State, &l.Reason, &created, &updated, &l.CarriedRun, &l.CarriedFrom); err != nil {
		return Lease{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if l.CreatedAt, err = parseTime(created); err != nil {
		return Lease{}, err
	}
	if l.UpdatedAt, err = parseTime(updated); err != nil {
		return Lease{}, err
	}
	return l, nil
}
