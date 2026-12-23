package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrNotLatest is a delta taken from a version older than the latest
	// kept: its comparison would miss the changes in between.
	ErrNotLatest = errors.New("not the latest version")
	// ErrDecided is a proposal a person already decided.
	ErrDecided = errors.New("already decided")
	// ErrInvalid is a ledger entry or approval missing what it needs.
	ErrInvalid = errors.New("invalid")
)

// Ledger states: a ticket carries the clause, or there is nothing to build
// for it, or it is deferred; the last two with a reason and no ticket.
const (
	LedgerCarried  = "carried"
	LedgerNothing  = "nothing"
	LedgerDeferred = "deferred"
)

// Proposal states. A proposal dismissed by a person, or superseded by a
// draft or ticket carrying its clause, is closed with its reason and
// changes nothing.
const (
	ProposalProposed   = "proposed"
	ProposalApproved   = "approved"
	ProposalDismissed  = "dismissed"
	ProposalSuperseded = "superseded"
)

// ProposalNewTicket is the kind of a proposal for a new ticket, as
// intake.ProposeTicket names it.
const ProposalNewTicket = "ticket"

// LedgerEntry is what carries one clause.
type LedgerEntry struct {
	Clause string
	Ticket string
	State  string
	Reason string
}

// IntakeProposal is a change a delta proposes: an edit to a ticket's
// criterion (edit), a new ticket (ticket) or a removal (remove), as
// intake.Proposal has them. Ticket is empty on a new ticket until a person
// approves it naming one.
type IntakeProposal struct {
	ID        int64
	DocID     int64
	Kind      string
	Ticket    string
	OldClause string
	NewClause string
	OldText   string
	NewText   string
	State     string
	Reason    string
	DecidedBy string
	DecidedAt time.Time
}

// IntakeDelta is what a delta adds beside the new version's clauses: the
// version it was compared with, the old clause each unchanged new one keeps
// the ledger entries of (old id to new id), the new clauses a ticket carries
// already, the old clauses no ticket carries any more, and the proposals.
type IntakeDelta struct {
	From      int64
	Keep      map[string]string
	Carry     []LedgerEntry
	Drop      []string
	Proposals []IntakeProposal
}

// checkEntry refuses an entry whose ticket does not fit its state.
func checkEntry(e LedgerEntry) error {
	switch e.State {
	case LedgerCarried:
		if strings.TrimSpace(e.Ticket) == "" {
			return errors.New("a carried clause needs the ticket carrying it")
		}
	case LedgerNothing, LedgerDeferred:
		if e.Ticket != "" || strings.TrimSpace(e.Reason) == "" {
			return fmt.Errorf("a clause marked %s has a reason and no ticket", e.State)
		}
	default:
		return fmt.Errorf("ledger state %q: use carried, nothing or deferred", e.State)
	}
	return nil
}

// SetLedger records what carries a clause kept in some intake. Setting the
// same entry again changes its reason only.
func (s *Store) SetLedger(ctx context.Context, e LedgerEntry) error {
	what := fmt.Sprintf("record what carries %s", e.Clause)
	if err := checkEntry(e); err != nil {
		return fmt.Errorf("%s: %w: %w", what, ErrInvalid, err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM intake_clauses WHERE clause_id = ?`, e.Clause).Scan(&n); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: no intake has that clause: %w", what, ErrNotFound)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO intake_ledger (clause_id, ticket, state, reason) VALUES (?, ?, ?, ?)
		ON CONFLICT (clause_id, ticket) DO UPDATE SET state = excluded.state, reason = excluded.reason`,
		e.Clause, e.Ticket, e.State, e.Reason); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// IntakeLedger is the ledger of one intake's clauses, in document order and
// by ticket within a clause, or an error wrapping ErrNotFound.
func (s *Store) IntakeLedger(ctx context.Context, id int64) ([]LedgerEntry, error) {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, fmt.Sprintf("read intake %d's ledger", id), scanLedger,
		`SELECT l.clause_id, l.ticket, l.state, l.reason FROM intake_ledger l
		 JOIN intake_clauses c ON c.clause_id = l.clause_id WHERE c.doc_id = ? ORDER BY c.seq, l.ticket`, id)
}

func scanLedger(sc scanner) (LedgerEntry, error) {
	var e LedgerEntry
	err := sc.Scan(&e.Clause, &e.Ticket, &e.State, &e.Reason)
	return e, err //nolint:wrapcheck // queryAll wraps
}

// IntakeByVersion is the kept version of a document, or an error wrapping
// ErrNotFound.
func (s *Store) IntakeByVersion(ctx context.Context, name, version string) (IntakeDoc, error) {
	d, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeColumns+` FROM intake_docs WHERE name = ? AND version = ?`, name, version))
	if err != nil {
		return IntakeDoc{}, notFound(err, fmt.Sprintf("get %s v%s", name, version))
	}
	return d, nil
}

// CreateIntakeDelta keeps a new version of a document as CreateIntake does,
// and in the same transaction moves the ledger entries of its unchanged
// clauses and keeps its proposals. A delta given no repo inherits the
// repo of the version it is compared with. A delta from a version that is no longer
// the latest is refused with an error wrapping ErrNotLatest.
func (s *Store) CreateIntakeDelta(ctx context.Context, d IntakeDoc, clauses []IntakeClause, delta IntakeDelta) (IntakeDoc, error) {
	return s.inIntakeTx(ctx, d, func(tx *sql.Tx) (IntakeDoc, error) {
		what := fmt.Sprintf("take in %s v%s", d.Name, d.Version)
		var from, latest, repo string
		if err := tx.QueryRowContext(ctx, `SELECT version, (SELECT version FROM intake_docs l WHERE l.name = f.name ORDER BY l.id DESC LIMIT 1),
			repo FROM intake_docs f WHERE id = ?`, delta.From).Scan(&from, &latest, &repo); err != nil {
			return IntakeDoc{}, notFound(err, what+": the version it is compared with")
		}
		if from != latest {
			return IntakeDoc{}, fmt.Errorf("%s: v%s is kept, so compare with it, not v%s: %w", what, latest, from, ErrNotLatest)
		}
		d.DeltaFrom = from
		if d.Repo == "" {
			d.Repo = repo
		}
		d, err := s.insertIntake(ctx, tx, d, clauses)
		if err != nil {
			return IntakeDoc{}, err
		}
		if err := keepDelta(ctx, tx, d.ID, delta); err != nil {
			return IntakeDoc{}, fmt.Errorf("%s: %w", what, err)
		}
		return d, nil
	})
}

// keepDelta moves the unchanged clauses' ledger entries to the new
// version's and keeps the proposals, in tx. An entry lives on the latest
// version a ticket's clause is known to hold for: left on the old one too,
// it would make its ticket look stale with nothing to approve.
func keepDelta(ctx context.Context, tx *sql.Tx, docID int64, delta IntakeDelta) error {
	for old, upd := range delta.Keep {
		if _, err := tx.ExecContext(ctx, `UPDATE OR REPLACE intake_ledger SET clause_id = ? WHERE clause_id = ?`, upd, old); err != nil {
			return fmt.Errorf("keep the ledger of %s: %w", old, err)
		}
	}
	for _, clause := range delta.Drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM intake_ledger WHERE clause_id = ? AND state = ?`, clause, LedgerCarried); err != nil {
			return fmt.Errorf("drop the carriers of %s: %w", clause, err)
		}
	}
	for _, e := range delta.Carry {
		if err := putLedger(ctx, tx, e); err != nil {
			return fmt.Errorf("carry %s on %s: %w", e.Clause, e.Ticket, err)
		}
	}
	for _, p := range delta.Proposals {
		if _, err := tx.ExecContext(ctx, `INSERT INTO intake_proposals (doc_id, kind, ticket, old_clause, new_clause, old_text, new_text, state)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, docID, p.Kind, p.Ticket, p.OldClause, p.NewClause, p.OldText, p.NewText, ProposalProposed); err != nil {
			return fmt.Errorf("keep a proposal: %w", err)
		}
	}
	return nil
}

const proposalColumns = `id, doc_id, kind, ticket, old_clause, new_clause, old_text, new_text, state, reason, decided_by, decided_at`

// IntakeProposals are the changes a delta proposed, in the order drafted,
// or an error wrapping ErrNotFound when there is no such intake.
func (s *Store) IntakeProposals(ctx context.Context, id int64) ([]IntakeProposal, error) {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, fmt.Sprintf("list intake %d's proposals", id), scanProposal,
		`SELECT `+proposalColumns+` FROM intake_proposals WHERE doc_id = ? ORDER BY id`, id)
}

// GetProposal returns one proposal, or an error wrapping ErrNotFound.
func (s *Store) GetProposal(ctx context.Context, id int64) (IntakeProposal, error) {
	p, err := scanProposal(s.db.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM intake_proposals WHERE id = ?`, id))
	if err != nil {
		return IntakeProposal{}, notFound(err, fmt.Sprintf("get proposal %d", id))
	}
	return p, nil
}

func scanProposal(sc scanner) (IntakeProposal, error) {
	var p IntakeProposal
	var decided string
	if err := sc.Scan(&p.ID, &p.DocID, &p.Kind, &p.Ticket, &p.OldClause, &p.NewClause, &p.OldText, &p.NewText,
		&p.State, &p.Reason, &p.DecidedBy, &decided); err != nil {
		return IntakeProposal{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	p.DecidedAt, err = parseOptionalTime(decided)
	return p, err
}

// ApproveProposal applies a proposal to the ledger: an edit moves its
// ticket from the old clause to the new, a removal drops the ticket from the
// old clause, and a new ticket carries the new clause, the ticket named by
// the person approving. An unknown proposal wraps ErrNotFound; one decided
// already wraps ErrDecided.
func (s *Store) ApproveProposal(ctx context.Context, id int64, by, ticket string) error {
	what := fmt.Sprintf("approve proposal %d", id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	p, err := scanProposal(tx.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM intake_proposals WHERE id = ?`, id))
	if err != nil {
		return notFound(err, what)
	}
	if p.State != ProposalProposed {
		return fmt.Errorf("%s: %s by %s: %w", what, p.State, p.DecidedBy, ErrDecided)
	}
	if p.Ticket == "" {
		p.Ticket = strings.TrimSpace(ticket)
	}
	if p.Ticket == "" {
		return fmt.Errorf("%s: name the ticket that carries %s: %w", what, p.NewClause, ErrInvalid)
	}
	if err := applyProposal(ctx, tx, p); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE intake_proposals SET state = ?, ticket = ?, decided_by = ?, decided_at = ? WHERE id = ?`,
		ProposalApproved, p.Ticket, by, s.stamp(), id); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func applyProposal(ctx context.Context, tx *sql.Tx, p IntakeProposal) error {
	if p.OldClause != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM intake_ledger WHERE clause_id = ? AND ticket = ?`, p.OldClause, p.Ticket); err != nil {
			return fmt.Errorf("drop %s from %s: %w", p.Ticket, p.OldClause, err)
		}
	}
	if p.NewClause == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO intake_ledger (clause_id, ticket, state, reason) VALUES (?, ?, ?, '')
		ON CONFLICT (clause_id, ticket) DO UPDATE SET state = excluded.state`, p.NewClause, p.Ticket, LedgerCarried); err != nil {
		return fmt.Errorf("carry %s on %s: %w", p.NewClause, p.Ticket, err)
	}
	return nil
}

// StaleClause is a clause a ticket carries in a version of its document
// older than the latest one kept.
type StaleClause struct {
	Clause string
	Doc    string
	Latest string
}

// StaleClauses are the clauses the ticket carries that are not in their
// document's latest version, by clause id.
func (s *Store) StaleClauses(ctx context.Context, ticket string) ([]StaleClause, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("find %s's clauses not at their latest version", ticket),
		func(sc scanner) (StaleClause, error) {
			var c StaleClause
			err := sc.Scan(&c.Clause, &c.Doc, &c.Latest)
			return c, err //nolint:wrapcheck // queryAll wraps
		},
		`SELECT DISTINCT l.clause_id, d.name, latest.version FROM intake_ledger l
		 JOIN intake_clauses c ON c.clause_id = l.clause_id
		 JOIN intake_docs d ON d.id = c.doc_id
		 JOIN intake_docs latest ON latest.id = (SELECT MAX(id) FROM intake_docs WHERE name = d.name)
		 WHERE l.ticket = ? AND d.id <> latest.id ORDER BY l.clause_id`, ticket)
}
