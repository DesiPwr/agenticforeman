package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrStaleFreeze means a freeze asked for a version older than the one
// already frozen, or one frozen over a version that is no longer frozen.
var ErrStaleFreeze = errors.New("stale freeze")

// ErrContractRefused means a freeze asked for a version the architect
// refused.
var ErrContractRefused = errors.New("contract version refused")

// ContractVersion is one version of a surface's contract. FrozenAt is zero
// until the architect freezes it, and RefusedAt until it refuses it;
// consumers build against the latest frozen version only.
type ContractVersion struct {
	RunID         int64
	Repo          string // the surface's repo
	Surface       string
	Version       int
	Author        string
	Body          string
	CreatedAt     time.Time
	FrozenAt      time.Time
	RefusedAt     time.Time
	RefusedReason string
}

// The calls below take a surface by reference (SurfaceRef): repo:name, or
// the name alone when one repo of the run has it.

// ProposeContract stores the next version of a surface's contract and returns
// it. The first proposal creates the contract; the surface must exist in the
// run.
func (s *Store) ProposeContract(ctx context.Context, runID int64, surface, author, body string) (ContractVersion, error) {
	what := fmt.Sprintf("propose contract for %s in run %d", surface, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	repo, name, err := resolveSurface(ctx, tx, runID, surface, "")
	if err != nil {
		return ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO contracts (run_id, repo, surface) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, runID, repo, name); err != nil {
		return ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	var version int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) + 1 FROM contract_versions WHERE run_id = ? AND repo = ? AND surface = ?`,
		runID, repo, name).Scan(&version); err != nil {
		return ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	now := s.now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO contract_versions (run_id, repo, surface, version, author, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		runID, repo, name, version, author, body, now.Format(timeLayout)); err != nil {
		return ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return ContractVersion{}, fmt.Errorf("%s: commit: %w", what, err)
	}
	return ContractVersion{RunID: runID, Repo: repo, Surface: name, Version: version, Author: author, Body: body, CreatedAt: now}, nil
}

// FreezeContract freezes one version of a run's contract and makes it the
// version consumers read. Freezing the version already frozen does nothing;
// an older one returns ErrStaleFreeze, so readers never go back. A version
// the run does not have returns an error wrapping ErrNotFound.
func (s *Store) FreezeContract(ctx context.Context, runID int64, surface string, version int) error {
	what := fmt.Sprintf("freeze contract %s v%d in run %d", surface, version, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	sf, err := resolveRef(ctx, tx, what, runID, surface)
	if err != nil {
		return err
	}
	frozen, err := frozenVersion(ctx, tx, what, sf, version)
	if err != nil || version == frozen {
		return err
	}
	if err := s.freeze(ctx, tx, what, sf, version); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}

// surfaceKey is a surface's identity in a run.
type surfaceKey struct {
	runID      int64
	repo, name string
}

// resolveRef resolves a surface reference in tx, wrapping its error in what.
func resolveRef(ctx context.Context, q rowsQuerier, what string, runID int64, ref string) (surfaceKey, error) {
	repo, name, err := resolveSurface(ctx, q, runID, ref, "")
	if err != nil {
		return surfaceKey{}, fmt.Errorf("%s: %w", what, err)
	}
	return surfaceKey{runID: runID, repo: repo, name: name}, nil
}

// PauseSend is one consumer's pause and the blocking message carrying it.
type PauseSend struct {
	Pause   Pause
	Message Message
	// Event, when its Kind is set, is recorded in the same transaction as
	// the pause it describes, so a reader that sees the pause sees its event
	// and nothing reacting to the pause can record its own events first.
	Event Event
}

// FreezeContractPausing freezes version over the frozen version from and
// sends every pause, in one transaction: either version is frozen with every
// consumer paused, or nothing changes and a retry starts again from from. It
// returns the tickets it paused, skipping any already paused for version, so
// a repeat pauses no one twice. When version is frozen already it only sends
// the missing pauses, which repairs a store left by older code that froze
// first and paused after. Any other frozen version returns ErrStaleFreeze,
// since the pauses were worked out against from. Each pause is on the
// frozen surface, whatever its Surface says.
func (s *Store) FreezeContractPausing(ctx context.Context, runID int64, surface string, version, from int, pauses []PauseSend) ([]string, error) {
	what := fmt.Sprintf("freeze contract %s v%d over v%d in run %d", surface, version, from, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	sf, err := resolveRef(ctx, tx, what, runID, surface)
	if err != nil {
		return nil, err
	}
	frozen, err := frozenVersion(ctx, tx, what, sf, version)
	if err != nil {
		return nil, err
	}
	if (frozen != from && frozen != version) || version <= from {
		return nil, fmt.Errorf("%s: v%d is frozen: %w", what, frozen, ErrStaleFreeze)
	}
	if frozen == from {
		if err := s.freeze(ctx, tx, what, sf, version); err != nil {
			return nil, err
		}
	}
	sent, err := s.insertMissingPauses(ctx, tx, sf, version, pauses)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := s.insertPauseEvents(ctx, tx, sent); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return pausedTickets(sent), nil
}

// insertMissingPauses sends each pause whose ticket has none for the
// surface at version yet, acknowledged or not, and returns those it sent.
func (s *Store) insertMissingPauses(ctx context.Context, tx *sql.Tx, sf surfaceKey, version int, pauses []PauseSend) ([]PauseSend, error) {
	sent := []PauseSend{}
	for _, ps := range pauses {
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM contract_pauses WHERE run_id = ? AND ticket_key = ? AND repo = ? AND surface = ? AND to_version = ?`,
			ps.Pause.RunID, ps.Pause.TicketKey, sf.repo, sf.name, version).Scan(&n); err != nil {
			return nil, fmt.Errorf("pauses of %s: %w", ps.Pause.TicketKey, err)
		}
		if n > 0 {
			continue
		}
		p := ps.Pause
		p.Repo, p.Surface = sf.repo, sf.name
		if _, err := s.insertPause(ctx, tx, p, ps.Message); err != nil {
			return nil, err
		}
		sent = append(sent, ps)
	}
	return sent, nil
}

// insertPauseEvents records the event of each pause sent that has one.
func (s *Store) insertPauseEvents(ctx context.Context, tx *sql.Tx, sent []PauseSend) error {
	for _, ps := range sent {
		if ps.Event.Kind == "" {
			continue
		}
		if err := s.insertEvent(ctx, tx, ps.Event); err != nil {
			return err
		}
	}
	return nil
}

func pausedTickets(sent []PauseSend) []string {
	out := make([]string, len(sent))
	for i, ps := range sent {
		out[i] = ps.Pause.TicketKey
	}
	return out
}

// PreviousFrozen returns the newest version older than version that was ever
// frozen, or an error wrapping ErrNotFound when none was. It is what a
// repairing freeze of version works out its difference from.
func (s *Store) PreviousFrozen(ctx context.Context, runID int64, surface string, version int) (ContractVersion, error) {
	what := fmt.Sprintf("contract %s frozen before v%d in run %d", surface, version, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return ContractVersion{}, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+contractVersionColumns+` FROM contract_versions v
		 WHERE v.run_id = ? AND v.repo = ? AND v.surface = ? AND v.version < ? AND v.frozen_at <> ''
		 ORDER BY v.version DESC LIMIT 1`, runID, sf.repo, sf.name, version)
	cv, err := scanContractVersion(row)
	if err != nil {
		return ContractVersion{}, notFound(err, what)
	}
	return cv, nil
}

// frozenVersion returns the surface's frozen version, 0 for none, checking
// that version exists and is not older than it.
func frozenVersion(ctx context.Context, tx *sql.Tx, what string, sf surfaceKey, version int) (int, error) {
	var frozen int
	var refused string
	err := tx.QueryRowContext(ctx,
		`SELECT c.frozen_version, v.refused_at FROM contracts c
		 JOIN contract_versions v ON v.run_id = c.run_id AND v.repo = c.repo AND v.surface = c.surface
		 WHERE c.run_id = ? AND c.repo = ? AND c.surface = ? AND v.version = ?`, sf.runID, sf.repo, sf.name, version).Scan(&frozen, &refused)
	if err != nil {
		return 0, notFound(err, what)
	}
	if version < frozen {
		return 0, fmt.Errorf("%s: v%d is frozen: %w", what, frozen, ErrStaleFreeze)
	}
	if refused != "" {
		return 0, fmt.Errorf("%s: %w", what, ErrContractRefused)
	}
	return frozen, nil
}

func (s *Store) freeze(ctx context.Context, tx *sql.Tx, what string, sf surfaceKey, version int) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE contract_versions SET frozen_at = ? WHERE run_id = ? AND repo = ? AND surface = ? AND version = ?`,
		s.stamp(), sf.runID, sf.repo, sf.name, version); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE contracts SET frozen_version = ? WHERE run_id = ? AND repo = ? AND surface = ?`,
		version, sf.runID, sf.repo, sf.name); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// RepoFrozenContracts returns, for each of the repo's surfaces, the frozen
// contract from the newest run that froze one. Contracts are kept per repo,
// so the next epic builds on them rather than rediscovering them.
func (s *Store) RepoFrozenContracts(ctx context.Context, repo string) ([]ContractVersion, error) {
	if repo == "" {
		return nil, errors.New("repo frozen contracts: a repo is required")
	}
	return queryAll(ctx, s.db, "frozen contracts in "+repo, scanContractVersion,
		`SELECT `+contractVersionColumns+` FROM contracts c
		 JOIN contract_versions v ON v.run_id = c.run_id AND v.repo = c.repo AND v.surface = c.surface AND v.version = c.frozen_version
		 WHERE c.repo = ? COLLATE NOCASE AND c.frozen_version > 0
		   AND c.run_id = (SELECT MAX(c2.run_id) FROM contracts c2
		                   WHERE c2.repo = c.repo COLLATE NOCASE AND c2.surface = c.surface AND c2.frozen_version > 0)
		 ORDER BY v.surface`, repo)
}

const contractVersionColumns = `v.run_id, v.repo, v.surface, v.version, v.author, v.body, v.created_at, v.frozen_at, v.refused_at, v.refused_reason`

// FrozenContract returns the frozen version of a run's contract, or an error
// wrapping ErrNotFound when none is frozen yet.
func (s *Store) FrozenContract(ctx context.Context, runID int64, surface string) (ContractVersion, error) {
	what := fmt.Sprintf("frozen contract %s in run %d", surface, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return ContractVersion{}, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+contractVersionColumns+` FROM contracts c
		 JOIN contract_versions v ON v.run_id = c.run_id AND v.repo = c.repo AND v.surface = c.surface AND v.version = c.frozen_version
		 WHERE c.run_id = ? AND c.repo = ? AND c.surface = ?`, runID, sf.repo, sf.name)
	cv, err := scanContractVersion(row)
	if err != nil {
		return ContractVersion{}, notFound(err, what)
	}
	return cv, nil
}

// FrozenFromOtherRepos returns the frozen contracts a ticket consumes on
// surfaces of a repo other than its own, by surface. A contract's file lives
// in its producer's repo, so a consumer elsewhere never finds it in its
// worktree; its brief carries the frozen text instead.
func (s *Store) FrozenFromOtherRepos(ctx context.Context, runID int64, ticket string) ([]ContractVersion, error) {
	what := fmt.Sprintf("frozen contracts %s consumes from other repos in run %d", ticket, runID)
	repo, err := ticketRepo(ctx, s.db, runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return queryAll(ctx, s.db, what, scanContractVersion,
		`SELECT `+contractVersionColumns+` FROM ticket_surfaces ts
		 JOIN contracts c ON c.run_id = ts.run_id AND c.repo = ts.repo AND c.surface = ts.surface AND c.frozen_version > 0
		 JOIN contract_versions v ON v.run_id = c.run_id AND v.repo = c.repo AND v.surface = c.surface AND v.version = c.frozen_version
		 WHERE ts.run_id = ? AND ts.ticket_key = ? AND ts.relation = 'consumes' AND ts.repo <> ?
		 ORDER BY v.surface, v.repo`, runID, ticket, repo)
}

// ListContractVersions returns every version of a run's contract, oldest
// first.
func (s *Store) ListContractVersions(ctx context.Context, runID int64, surface string) ([]ContractVersion, error) {
	what := fmt.Sprintf("list contract versions of %s in run %d", surface, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, what, scanContractVersion,
		`SELECT `+contractVersionColumns+` FROM contract_versions v
		 WHERE v.run_id = ? AND v.repo = ? AND v.surface = ? ORDER BY v.version`, runID, sf.repo, sf.name)
}

func scanContractVersion(sc scanner) (ContractVersion, error) {
	var cv ContractVersion
	var created, frozen, refused string
	if err := sc.Scan(&cv.RunID, &cv.Repo, &cv.Surface, &cv.Version, &cv.Author, &cv.Body, &created, &frozen, &refused, &cv.RefusedReason); err != nil {
		return ContractVersion{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if cv.CreatedAt, err = parseTime(created); err != nil {
		return ContractVersion{}, err
	}
	if cv.FrozenAt, err = parseOptionalTime(frozen); err != nil {
		return ContractVersion{}, err
	}
	if cv.RefusedAt, err = parseOptionalTime(refused); err != nil {
		return ContractVersion{}, err
	}
	return cv, nil
}
