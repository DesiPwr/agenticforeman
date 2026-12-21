package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// States of a request to change a frozen contract.
const (
	ChangeRequested = "requested"
	ChangeAccepted  = "accepted"
	ChangeRefused   = "refused"
)

// ContractChange is a builder's request to change a frozen contract, made
// against FromVersion. Decision is the architect's reason, or the
// alternative when refused; ToVersion is the version an accepted change
// published.
type ContractChange struct {
	ID          int64
	RunID       int64
	Repo        string // the surface's repo
	Surface     string
	TicketKey   string
	Agent       string
	FromVersion int
	Change      string
	Reason      string
	State       string
	Decision    string
	ToVersion   int
	CreatedAt   time.Time
	DecidedAt   time.Time
}

// RequestContractChange stores a change request in state requested and
// returns it with its id. With no Repo, Surface is a reference, and a name
// alone is the ticket's repo's surface when it has one.
func (s *Store) RequestContractChange(ctx context.Context, c ContractChange) (ContractChange, error) {
	what := fmt.Sprintf("request a change to %s in run %d", c.Surface, c.RunID)
	if c.Surface == "" || c.TicketKey == "" || c.Change == "" || c.Reason == "" {
		return ContractChange{}, fmt.Errorf("%s: a surface, ticket, change and reason are all required", what)
	}
	if c.Repo == "" {
		prefer, err := ticketRepo(ctx, s.db, c.RunID, c.TicketKey)
		if err != nil {
			return ContractChange{}, fmt.Errorf("%s: %w", what, err)
		}
		if c.Repo, c.Surface, err = resolveSurface(ctx, s.db, c.RunID, c.Surface, prefer); err != nil {
			return ContractChange{}, fmt.Errorf("%s: %w", what, err)
		}
	}
	c.State, c.CreatedAt = ChangeRequested, s.now().UTC()
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO contract_changes (run_id, repo, surface, ticket_key, agent, from_version, change, reason, state, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.RunID, c.Repo, c.Surface, c.TicketKey, c.Agent, c.FromVersion, c.Change, c.Reason, c.State, c.CreatedAt.Format(timeLayout))
	if err != nil {
		return ContractChange{}, err
	}
	c.ID = id
	return c, nil
}

const contractChangeColumns = `id, run_id, repo, surface, ticket_key, agent, from_version, change, reason, state, decision, to_version, created_at, decided_at`

// ContractChangeByID returns one of a run's change requests, or an error
// wrapping ErrNotFound.
func (s *Store) ContractChangeByID(ctx context.Context, runID, id int64) (ContractChange, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+contractChangeColumns+` FROM contract_changes WHERE run_id = ? AND id = ?`, runID, id)
	c, err := scanContractChange(row)
	if err != nil {
		return ContractChange{}, notFound(err, fmt.Sprintf("contract change %d in run %d", id, runID))
	}
	return c, nil
}

// PendingContractChanges returns the run's requests still waiting for the
// architect, oldest first.
func (s *Store) PendingContractChanges(ctx context.Context, runID int64) ([]ContractChange, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("pending contract changes in run %d", runID), scanContractChange,
		`SELECT `+contractChangeColumns+` FROM contract_changes WHERE run_id = ? AND state = ? ORDER BY id`, runID, ChangeRequested)
}

// DecideContractChange accepts or refuses a requested change, once: a
// request already decided is not changed again.
func (s *Store) DecideContractChange(ctx context.Context, runID, id int64, state, decision string, toVersion int) error {
	what := fmt.Sprintf("decide contract change %d in run %d", id, runID)
	if !slices.Contains([]string{ChangeAccepted, ChangeRefused}, state) {
		return fmt.Errorf("%s: %q is not accepted or refused", what, state)
	}
	c, err := s.ContractChangeByID(ctx, runID, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if c.State != ChangeRequested {
		return fmt.Errorf("%s: %w", what, errors.New("it is "+c.State+" already"))
	}
	return execOne(ctx, s.db, what,
		`UPDATE contract_changes SET state = ?, decision = ?, to_version = ?, decided_at = ? WHERE run_id = ? AND id = ? AND state = ?`,
		state, decision, toVersion, s.stamp(), runID, id, ChangeRequested)
}

// AcceptContractChange accepts a requested change in one transaction: body
// becomes the surface's next version, frozen over the version the request
// was made against, with the pauses built from the two versions, and the
// request is marked accepted. Any failure writes nothing, so the request
// stays requested and can be decided again. ErrStaleFreeze means the
// request's version is no longer the frozen one. The event accepted builds
// is recorded in the same transaction, ahead of the pauses' events, so the
// asker that also consumes the surface ends paused. pauses and accepted run
// inside the transaction and must not use the store.
func (s *Store) AcceptContractChange(ctx context.Context, runID, id int64, author, body, decision string,
	pauses func(from, cur ContractVersion) []PauseSend, accepted func(c ContractChange, paused []string) Event,
) (ContractChange, []string, error) {
	what := fmt.Sprintf("accept contract change %d in run %d", id, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	c, err := scanContractChange(tx.QueryRowContext(ctx,
		`SELECT `+contractChangeColumns+` FROM contract_changes WHERE run_id = ? AND id = ?`, runID, id))
	if err != nil {
		return ContractChange{}, nil, notFound(err, what)
	}
	if c.State != ChangeRequested {
		return ContractChange{}, nil, fmt.Errorf("%s: it is %s already", what, c.State)
	}
	from, cur, err := s.publishOver(ctx, tx, what, c, author, body)
	if err != nil {
		return ContractChange{}, nil, err
	}
	sf := surfaceKey{runID: c.RunID, repo: c.Repo, name: c.Surface}
	sent, err := s.insertMissingPauses(ctx, tx, sf, cur.Version, pauses(from, cur))
	if err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: %w", what, err)
	}
	paused := pausedTickets(sent)
	c.State, c.Decision, c.ToVersion, c.DecidedAt = ChangeAccepted, decision, cur.Version, s.now().UTC()
	if err := s.insertEvent(ctx, tx, accepted(c, paused)); err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := s.insertPauseEvents(ctx, tx, sent); err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE contract_changes SET state = ?, decision = ?, to_version = ?, decided_at = ? WHERE run_id = ? AND id = ?`,
		c.State, c.Decision, c.ToVersion, c.DecidedAt.Format(timeLayout), runID, id); err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return ContractChange{}, nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return c, paused, nil
}

// publishOver stores body as the next version of the request's surface and
// freezes it, returning the version it replaces and the new one.
func (s *Store) publishOver(ctx context.Context, tx *sql.Tx, what string, c ContractChange, author, body string) (ContractVersion, ContractVersion, error) {
	from, err := scanContractVersion(tx.QueryRowContext(ctx,
		`SELECT `+contractVersionColumns+` FROM contract_versions v
		 JOIN contracts c ON c.run_id = v.run_id AND c.repo = v.repo AND c.surface = v.surface
		 WHERE v.run_id = ? AND v.repo = ? AND v.surface = ? AND v.version = c.frozen_version`, c.RunID, c.Repo, c.Surface))
	if err != nil {
		return ContractVersion{}, ContractVersion{}, notFound(err, what+": the frozen contract")
	}
	if from.Version != c.FromVersion {
		return ContractVersion{}, ContractVersion{}, fmt.Errorf("%s: it was made against v%d, but v%d is frozen: %w",
			what, c.FromVersion, from.Version, ErrStaleFreeze)
	}
	cur := ContractVersion{RunID: c.RunID, Repo: c.Repo, Surface: c.Surface, Version: from.Version, Author: author, Body: body, CreatedAt: s.now().UTC()}
	if err := tx.QueryRowContext(ctx,
		`SELECT MAX(version) + 1 FROM contract_versions WHERE run_id = ? AND repo = ? AND surface = ?`,
		c.RunID, c.Repo, c.Surface).Scan(&cur.Version); err != nil {
		return ContractVersion{}, ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO contract_versions (run_id, repo, surface, version, author, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.RunID, c.Repo, c.Surface, cur.Version, author, body, cur.CreatedAt.Format(timeLayout)); err != nil {
		return ContractVersion{}, ContractVersion{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := s.freeze(ctx, tx, what, surfaceKey{runID: c.RunID, repo: c.Repo, name: c.Surface}, cur.Version); err != nil {
		return ContractVersion{}, ContractVersion{}, err
	}
	cur.FrozenAt = s.now().UTC()
	return from, cur, nil
}

func scanContractChange(sc scanner) (ContractChange, error) {
	var c ContractChange
	var created, decided string
	if err := sc.Scan(&c.ID, &c.RunID, &c.Repo, &c.Surface, &c.TicketKey, &c.Agent, &c.FromVersion, &c.Change, &c.Reason,
		&c.State, &c.Decision, &c.ToVersion, &created, &decided); err != nil {
		return ContractChange{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if c.CreatedAt, err = parseTime(created); err != nil {
		return ContractChange{}, err
	}
	if c.DecidedAt, err = parseOptionalTime(decided); err != nil {
		return ContractChange{}, err
	}
	return c, nil
}
