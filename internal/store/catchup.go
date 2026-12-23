package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A proposal moves a ticket one version on. What follows keeps it from being
// left there when later versions were taken in meanwhile.

// ClauseIntake is the intake that keeps clause, or an error wrapping
// ErrNotFound.
func (s *Store) ClauseIntake(ctx context.Context, clause string) (IntakeDoc, error) {
	d, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeColumns+` FROM intake_docs
		WHERE id = (SELECT doc_id FROM intake_clauses WHERE clause_id = ? LIMIT 1)`, clause))
	if err != nil {
		return IntakeDoc{}, notFound(err, "find the intake of "+clause)
	}
	return d, nil
}

// VersionAfter is the version of d's document kept next after d, whether
// as a delta or whole, or an error wrapping ErrNotFound when d is the latest.
func (s *Store) VersionAfter(ctx context.Context, d IntakeDoc) (IntakeDoc, error) {
	next, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeColumns+` FROM intake_docs
		WHERE name = ? AND id > ? ORDER BY id LIMIT 1`, d.Name, d.ID))
	if err != nil {
		return IntakeDoc{}, notFound(err, fmt.Sprintf("find the version after %s v%s", d.Name, d.Version))
	}
	return next, nil
}

// CatchUpCarrier moves ticket's carried entry from the clause from to the
// clause to, the same statement in a later version, and keeps next, when
// given, as the proposal for the change that comes after it, returning its
// id. A step proposed for the ticket already, however decided, is not
// proposed again. An open new-ticket proposal for the same step is closed:
// it was drafted because no ticket carried the clause, and one does now.
func (s *Store) CatchUpCarrier(ctx context.Context, ticket, from, to string, next *IntakeProposal) (int64, error) {
	what := fmt.Sprintf("bring %s on %s up to date", ticket, from)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	if to != from {
		if _, err := tx.ExecContext(ctx, `UPDATE OR REPLACE intake_ledger SET clause_id = ?
			WHERE clause_id = ? AND ticket = ? AND state = ?`, to, from, ticket, LedgerCarried); err != nil {
			return 0, fmt.Errorf("%s: %w", what, err)
		}
	}
	var id int64
	if next != nil {
		if id, err = s.proposeNext(ctx, tx, *next); err != nil {
			return 0, fmt.Errorf("%s: %w", what, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return id, nil
}

// proposeNext keeps p in tx unless its step was proposed for its ticket
// already, and returns the id of the one that stands.
func (s *Store) proposeNext(ctx context.Context, tx *sql.Tx, p IntakeProposal) (int64, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE intake_proposals SET state = ?, reason = ?, decided_by = 'afm', decided_at = ?
		WHERE state = ? AND kind = ? AND old_clause = ? AND new_clause = ?`,
		ProposalSuperseded, "superseded by the edit to "+p.Ticket+", which carries "+p.OldClause, s.stamp(),
		ProposalProposed, ProposalNewTicket, p.OldClause, p.NewClause); err != nil {
		return 0, fmt.Errorf("close the new-ticket proposal for %s: %w", p.NewClause, err)
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM intake_proposals
		WHERE ticket = ? AND old_clause = ? AND new_clause = ?`, p.Ticket, p.OldClause, p.NewClause).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return 0, fmt.Errorf("look for a proposal already made: %w", err)
		}
		return id, nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO intake_proposals (doc_id, kind, ticket, old_clause, new_clause, old_text, new_text, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, p.DocID, p.Kind, p.Ticket, p.OldClause, p.NewClause, p.OldText, p.NewText, ProposalProposed)
	if err != nil {
		return 0, fmt.Errorf("keep a proposal: %w", err)
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, fmt.Errorf("read the proposal's id: %w", err)
	}
	return id, nil
}
