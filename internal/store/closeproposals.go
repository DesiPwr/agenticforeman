package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// DismissProposal closes a proposal a person decided not to apply, with
// their reason. Nothing is applied to the ledger or the tracker. A blank
// reason wraps ErrInvalid, an unknown proposal ErrNotFound, and one decided
// already ErrDecided.
func (s *Store) DismissProposal(ctx context.Context, id int64, by, reason string) error {
	what := fmt.Sprintf("dismiss proposal %d", id)
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fmt.Errorf("%s: say why: %w", what, ErrInvalid)
	}
	p, err := s.GetProposal(ctx, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if p.State != ProposalProposed {
		return fmt.Errorf("%s: %s by %s: %w", what, p.State, p.DecidedBy, ErrDecided)
	}
	return s.closeProposal(ctx, s.db, what, id, ProposalDismissed, by, reason)
}

// SupersedeProposal closes an open proposal as superseded, by afm, with
// reason; one decided already wraps ErrDecided.
func (s *Store) SupersedeProposal(ctx context.Context, id int64, reason string) error {
	return s.closeProposal(ctx, s.db, fmt.Sprintf("supersede proposal %d", id), id, ProposalSuperseded, "afm", reason)
}

// closeProposal closes an open proposal in state with reason; one closed
// meanwhile wraps ErrDecided.
func (s *Store) closeProposal(ctx context.Context, db execer, what string, id int64, state, by, reason string) error {
	res, err := db.ExecContext(ctx, `UPDATE intake_proposals SET state = ?, reason = ?, decided_by = ?, decided_at = ?
		WHERE id = ? AND state = ?`, state, reason, by, s.stamp(), id, ProposalProposed)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("%s: %w", what, ErrDecided)
	}
	return nil
}

// supersedeByDrafts closes, in tx, each open new-ticket proposal for a
// clause one of drafts carries, naming the draft: drafting the version
// carries the clause, so a ticket for it as well would be a duplicate.
func (s *Store) supersedeByDrafts(ctx context.Context, tx *sql.Tx, docID int64, drafts []IntakeDraft) error {
	for _, d := range drafts {
		for _, c := range d.Clauses {
			if _, err := tx.ExecContext(ctx, `UPDATE intake_proposals SET state = ?, reason = ?, decided_by = 'afm', decided_at = ?
				WHERE state = ? AND kind = ? AND new_clause = ?`,
				ProposalSuperseded, fmt.Sprintf("superseded by draft %s of intake %d", d.ID, docID), s.stamp(),
				ProposalProposed, ProposalNewTicket, c); err != nil {
				return fmt.Errorf("supersede proposals for %s: %w", c, err)
			}
		}
	}
	return nil
}

// CarriedBy are the tickets the ledger records carrying clause, in key
// order; none when no ticket carries it.
func (s *Store) CarriedBy(ctx context.Context, clause string) ([]string, error) {
	return queryAll(ctx, s.db, "find the tickets carrying "+clause, func(sc scanner) (string, error) {
		var t string
		err := sc.Scan(&t)
		return t, err //nolint:wrapcheck // queryAll wraps
	}, `SELECT ticket FROM intake_ledger WHERE clause_id = ? AND state = ? AND ticket != '' ORDER BY ticket`, clause, LedgerCarried)
}

// Settlement is why a clause needs no new ticket: the tickets carrying it,
// or else the ledger's mark of nothing to build or deferred with its
// reason. The zero Settlement settles nothing.
type Settlement struct {
	Clause   string
	Carriers []string
	State    string
	Reason   string
}

// Settled says whether anything settles the clause.
func (t Settlement) Settled() bool { return len(t.Carriers) > 0 || t.State != "" }

// Superseded is the reason a new-ticket proposal for the clause is closed
// with, naming what settles it.
func (t Settlement) Superseded() string {
	if len(t.Carriers) > 0 {
		return "superseded by " + strings.Join(t.Carriers, ", ") + ", which carries " + t.Clause
	}
	return "superseded by the ledger, which marks " + t.Clause + " " + MarkName(t.State) + ": " + t.Reason
}

// MarkName is a ledger mark as a person reads it.
func MarkName(state string) string {
	if state == LedgerNothing {
		return "nothing to build"
	}
	return state
}

// Settlement is what settles clause in the ledger; carriers win over a
// mark, and a clause with neither has the zero Settlement.
func (s *Store) Settlement(ctx context.Context, clause string) (Settlement, error) {
	keys, err := s.CarriedBy(ctx, clause)
	if err != nil || len(keys) > 0 {
		return Settlement{Clause: clause, Carriers: keys}, err
	}
	marks, err := queryAll(ctx, s.db, "find the mark on "+clause, scanLedger,
		`SELECT clause_id, ticket, state, reason FROM intake_ledger WHERE clause_id = ? AND state IN (?, ?) ORDER BY state`,
		clause, LedgerDeferred, LedgerNothing)
	if err != nil || len(marks) == 0 {
		return Settlement{}, err
	}
	return Settlement{Clause: clause, State: marks[0].State, Reason: marks[0].Reason}, nil
}

// supersedeByMarks closes, in tx, each open new-ticket proposal for a
// clause one of marks says nothing to build or deferred, naming the mark
// and its reason: a ticket for it would be one drafting decided against.
func (s *Store) supersedeByMarks(ctx context.Context, tx *sql.Tx, marks []LedgerEntry) error {
	for _, m := range marks {
		reason := Settlement{Clause: m.Clause, State: m.State, Reason: m.Reason}.Superseded()
		if _, err := tx.ExecContext(ctx, `UPDATE intake_proposals SET state = ?, reason = ?, decided_by = 'afm', decided_at = ?
			WHERE state = ? AND kind = ? AND new_clause = ?`,
			ProposalSuperseded, reason, s.stamp(), ProposalProposed, ProposalNewTicket, m.Clause); err != nil {
			return fmt.Errorf("supersede proposals for %s: %w", m.Clause, err)
		}
	}
	return nil
}

// SupersedeSettledProposals closes, as superseded, every open new-ticket
// proposal whose clause a ticket already carries, or the ledger marks
// nothing to build or deferred, naming what settles it, and returns the
// proposals it closed. It clears proposals left open before drafting
// closed them itself, and finds nothing to do once run.
func (s *Store) SupersedeSettledProposals(ctx context.Context) ([]IntakeProposal, error) {
	const what = "close proposals whose clauses are settled"
	open, err := queryAll(ctx, s.db, what, scanProposal,
		`SELECT `+proposalColumns+` FROM intake_proposals p WHERE state = ? AND kind = ?
		 AND EXISTS (SELECT 1 FROM intake_ledger l WHERE l.clause_id = p.new_clause
		   AND (l.state = ? AND l.ticket != '' OR l.state IN (?, ?)))
		 ORDER BY id`, ProposalProposed, ProposalNewTicket, LedgerCarried, LedgerNothing, LedgerDeferred)
	if err != nil {
		return nil, err
	}
	var out []IntakeProposal
	for _, p := range open {
		t, err := s.Settlement(ctx, p.NewClause)
		if err != nil {
			return out, err
		}
		reason := t.Superseded()
		if err := s.closeProposal(ctx, s.db, what, p.ID, ProposalSuperseded, "afm", reason); err != nil {
			return out, err
		}
		p.State, p.Reason, p.DecidedBy = ProposalSuperseded, reason, "afm"
		out = append(out, p)
	}
	return out, nil
}
