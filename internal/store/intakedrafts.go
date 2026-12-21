package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// DraftWaiting is the state a draft is kept in when none is given: it
// waits for a person.
const DraftWaiting = "draft"

// IntakeDraft is one ticket an intake drafted, kept in afm until it is
// created in the tracker. Clauses are the clause ids it carries; DependsOn
// names other drafts of the same intake by id, or tracker keys. State is
// where it is on its way to the tracker (draft, approved, dropped, created
// or held, as package drafts names them); Ticket and URL are set once it
// is created, Problem when its read-back failed, DecidedBy by whoever last
// decided on it. Description is the rest of the ticket in Markdown;
// Reasons says, for any of DependsOn, what it runs through.
type IntakeDraft struct {
	ID          string
	Summary     string
	Kind        string
	Repo        string
	Size        string
	Description string
	Criteria    []string
	DependsOn   []string
	Reasons     map[string]string
	Clauses     []string
	State       string
	Ticket      string
	URL         string
	Problem     string
	DecidedBy   string
	// CriteriaSource is set only for a ticket that existed before afm:
	// where its criteria were found (found, recovered or missing). Linked
	// says its clauses are settled: its description named them, or the
	// drafting agent answered for it. Until then each read asks again.
	CriteriaSource string
	Linked         bool
}

// SaveIntakeDrafts replaces an intake's drafts with drafts, in order, and
// records marks, the clauses drafting marked nothing to build or deferred,
// in one transaction: a mark refused leaves the old drafts in place. Each
// open new-ticket proposal for a clause a draft carries is closed as
// superseded by that draft, and one for a marked clause by its mark. An
// unknown intake wraps ErrNotFound; a mark without a reason ErrInvalid. Once
// any draft is in the tracker, replacing them would lose its key, so it is
// refused with an error wrapping ErrExists.
func (s *Store) SaveIntakeDrafts(ctx context.Context, id int64, drafts []IntakeDraft, marks []LedgerEntry) error {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return err
	}
	what := fmt.Sprintf("keep intake %d's drafts", id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var created int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM intake_drafts WHERE doc_id = ? AND ticket != ''`, id).Scan(&created); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if created > 0 {
		return fmt.Errorf("%s: %d already in the tracker: %w", what, created, ErrExists)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM intake_drafts WHERE doc_id = ?`, id); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for i, d := range drafts {
		if err := insertDraft(ctx, tx, id, i+1, d); err != nil {
			return fmt.Errorf("%s: draft %s: %w", what, d.ID, err)
		}
	}
	if err := s.supersedeByDrafts(ctx, tx, id, drafts); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := s.putMarks(ctx, tx, marks); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// putMarks records, in tx, the clauses drafting marked nothing to build or
// deferred, and closes the open new-ticket proposals for them. A mark
// without a reason wraps ErrInvalid.
func (s *Store) putMarks(ctx context.Context, tx *sql.Tx, marks []LedgerEntry) error {
	for _, m := range marks {
		if err := checkEntry(m); err != nil {
			return fmt.Errorf("mark %s: %w: %w", m.Clause, ErrInvalid, err)
		}
		if err := putLedger(ctx, tx, m); err != nil {
			return fmt.Errorf("mark %s: %w", m.Clause, err)
		}
	}
	return s.supersedeByMarks(ctx, tx, marks)
}

// AddIntakeDraft puts d after an intake's other drafts, leaving them as they
// are, as a follow-up joins drafts already in the tracker. An unknown intake
// wraps ErrNotFound; an id already used wraps ErrExists.
func (s *Store) AddIntakeDraft(ctx context.Context, id int64, d IntakeDraft) error {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return err
	}
	what := fmt.Sprintf("add draft %s to intake %d", d.ID, id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var used, seq int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN draft_id = ? THEN 1 END), COALESCE(MAX(seq), 0)
		FROM intake_drafts WHERE doc_id = ?`, d.ID, id).Scan(&used, &seq); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if used > 0 {
		return fmt.Errorf("%s: %w", what, ErrExists)
	}
	if err := insertDraft(ctx, tx, id, seq+1, d); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func insertDraft(ctx context.Context, tx *sql.Tx, id int64, seq int, d IntakeDraft) error {
	lists, err := jsonColumns(d.Criteria, d.DependsOn, d.Clauses)
	if err != nil {
		return err
	}
	reasons, err := reasonsColumn(d.Reasons)
	if err != nil {
		return err
	}
	state := d.State
	if state == "" {
		state = DraftWaiting
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO intake_drafts (doc_id, seq, draft_id, summary, kind, repo, size, criteria, depends_on, clauses,
		state, ticket, url, problem, decided_by, criteria_source, linked, description, dep_reasons)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, seq, d.ID, d.Summary, d.Kind, d.Repo, d.Size, lists[0], lists[1], lists[2], state, d.Ticket, d.URL, d.Problem, d.DecidedBy,
		d.CriteriaSource, d.Linked, d.Description, reasons)
	return err //nolint:wrapcheck // the caller names the draft
}

// reasonsColumn is a draft's dependency reasons as kept: a JSON object.
func reasonsColumn(r map[string]string) (string, error) {
	if r == nil {
		r = map[string]string{}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("dependency reasons: %w", err)
	}
	return string(data), nil
}

// AddExistingTicket keeps a ticket that existed in the tracker before afm
// as a draft of intake id, after its others, with its clauses carried by it
// in the ledger, in one transaction. An unknown intake wraps ErrNotFound; a
// draft id the intake has already ErrExists.
func (s *Store) AddExistingTicket(ctx context.Context, id int64, d IntakeDraft) error {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return err
	}
	what := fmt.Sprintf("keep ticket %s for intake %d", d.Ticket, id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var used, seq int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN draft_id = ? THEN 1 END), COALESCE(MAX(seq), 0)
		FROM intake_drafts WHERE doc_id = ?`, d.ID, id).Scan(&used, &seq); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if used > 0 {
		return fmt.Errorf("%s: %w", what, ErrExists)
	}
	if err := insertDraft(ctx, tx, id, seq+1, d); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := carry(ctx, tx, d.Ticket, d.Clauses); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// CarryClauses records that draft draftID of intake id, a ticket already,
// carries clauses as well as those it carried, on the draft and in the
// ledger, and marks it linked, even with no clauses: the drafting agent
// answered for it. A draft the intake does not have wraps ErrNotFound.
func (s *Store) CarryClauses(ctx context.Context, id int64, draftID string, clauses []string) error {
	what := fmt.Sprintf("link clauses to draft %s of intake %d", draftID, id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var ticket, raw string
	err = tx.QueryRowContext(ctx, `SELECT ticket, clauses FROM intake_drafts WHERE doc_id = ? AND draft_id = ?`, id, draftID).Scan(&ticket, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var had []string
	if err := json.Unmarshal([]byte(raw), &had); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for _, c := range clauses {
		if !slices.Contains(had, c) {
			had = append(had, c)
		}
	}
	list, err := json.Marshal(nonNilList(had))
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET clauses = ?, linked = 1 WHERE doc_id = ? AND draft_id = ?`, string(list), id, draftID); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := carry(ctx, tx, ticket, clauses); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// carry records, in tx, that ticket carries each of clauses.
func carry(ctx context.Context, tx *sql.Tx, ticket string, clauses []string) error {
	if ticket == "" {
		return nil
	}
	for _, c := range clauses {
		if err := putLedger(ctx, tx, LedgerEntry{Clause: c, Ticket: ticket, State: LedgerCarried}); err != nil {
			return fmt.Errorf("carry %s: %w", c, err)
		}
	}
	return nil
}

func putLedger(ctx context.Context, tx *sql.Tx, e LedgerEntry) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO intake_ledger (clause_id, ticket, state, reason) VALUES (?, ?, ?, ?)
		ON CONFLICT (clause_id, ticket) DO UPDATE SET state = excluded.state, reason = excluded.reason`,
		e.Clause, e.Ticket, e.State, e.Reason)
	return err //nolint:wrapcheck // the caller names the entry
}

// UpdateIntakeDrafts keeps the given drafts as they now are, by id, in one
// transaction: their title, description, criteria, state, ticket, URL, problem and who
// decided, which an empty DecidedBy leaves as it was. Each draft with a ticket records its clauses as carried by that
// ticket in the ledger, so the ledger links each clause to a tracker key. A
// draft the intake does not have wraps ErrNotFound and changes nothing.
func (s *Store) UpdateIntakeDrafts(ctx context.Context, id int64, drafts []IntakeDraft) error {
	what := fmt.Sprintf("update intake %d's drafts", id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, d := range drafts {
		if err := updateDraft(ctx, tx, id, d); err != nil {
			return fmt.Errorf("%s: draft %s: %w", what, d.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func updateDraft(ctx context.Context, tx *sql.Tx, id int64, d IntakeDraft) error {
	lists, err := jsonColumns(d.Criteria, d.DependsOn)
	if err != nil {
		return err
	}
	reasons, err := reasonsColumn(d.Reasons)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET summary = ?, description = ?, criteria = ?, depends_on = ?, dep_reasons = ?, state = ?, ticket = ?, url = ?, problem = ?,
		decided_by = CASE WHEN ? = '' THEN decided_by ELSE ? END
		WHERE doc_id = ? AND draft_id = ?`, d.Summary, d.Description, lists[0], lists[1], reasons, d.State, d.Ticket, d.URL, d.Problem,
		d.DecidedBy, d.DecidedBy, id, d.ID)
	if err != nil {
		return err //nolint:wrapcheck // the caller names the draft
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return carry(ctx, tx, d.Ticket, d.Clauses)
}

func nonNilList(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// TicketRepos maps each of keys that an intake created a draft for to the
// repo the draft named. A key no intake drafted, or drafted with no repo,
// is left out.
func (s *Store) TicketRepos(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		var repo string
		err := s.db.QueryRowContext(ctx, `SELECT repo FROM intake_drafts WHERE ticket = ? AND repo != ''
			ORDER BY doc_id DESC LIMIT 1`, k).Scan(&repo)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the repo ticket %s was drafted for: %w", k, err)
		}
		out[k] = repo
	}
	return out, nil
}

// IntakeDrafts returns an intake's drafts in the order drafted, none before
// drafting, or an error wrapping ErrNotFound for an unknown intake.
func (s *Store) IntakeDrafts(ctx context.Context, id int64) ([]IntakeDraft, error) {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, fmt.Sprintf("list intake %d's drafts", id), scanIntakeDraft,
		`SELECT draft_id, summary, kind, repo, size, criteria, depends_on, clauses, state, ticket, url, problem, decided_by, criteria_source, linked,
		description, dep_reasons
		FROM intake_drafts WHERE doc_id = ? ORDER BY seq`, id)
}

func scanIntakeDraft(sc scanner) (IntakeDraft, error) {
	var d IntakeDraft
	var criteria, deps, clauses, reasons string
	if err := sc.Scan(&d.ID, &d.Summary, &d.Kind, &d.Repo, &d.Size, &criteria, &deps, &clauses,
		&d.State, &d.Ticket, &d.URL, &d.Problem, &d.DecidedBy, &d.CriteriaSource, &d.Linked, &d.Description, &reasons); err != nil {
		return IntakeDraft{}, err //nolint:wrapcheck // queryAll wraps
	}
	if err := json.Unmarshal([]byte(reasons), &d.Reasons); err != nil {
		return IntakeDraft{}, fmt.Errorf("draft %s: dependency reasons: %w", d.ID, err)
	}
	if len(d.Reasons) == 0 {
		d.Reasons = nil
	}
	for _, c := range []struct {
		raw string
		to  *[]string
	}{{criteria, &d.Criteria}, {deps, &d.DependsOn}, {clauses, &d.Clauses}} {
		if err := json.Unmarshal([]byte(c.raw), c.to); err != nil {
			return IntakeDraft{}, fmt.Errorf("draft %s: %w", d.ID, err)
		}
	}
	return d, nil
}
