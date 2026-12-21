package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrClosed is returned, wrapped, when a decision already answered is
// answered again.
var ErrClosed = errors.New("already answered")

// Where a person decision stands.
const (
	PersonDecisionOpen     = "open"
	PersonDecisionAnswered = "answered"
)

// The kinds of person decision, which say who decides it: a product person
// (requirements, scope, behaviour), whoever owns the tickets (a builder's
// request to file, move or split one), or the operator (the build host,
// tooling, afm itself). A decision filed with no kind is a product one, so
// nothing a person must decide is hidden.
const (
	PersonDecisionProduct       = "product"
	PersonDecisionTicketRequest = "ticket-request"
	PersonDecisionOperator      = "operator"
)

// PersonDecisionKinds are every kind, in the order they are listed.
func PersonDecisionKinds() []string {
	return []string{PersonDecisionProduct, PersonDecisionTicketRequest, PersonDecisionOperator}
}

// How many options a person decision offers: a choice of one is no choice,
// and more than four is too many to weigh.
const (
	MinDecisionOptions = 2
	MaxDecisionOptions = 4
)

// PersonDecision is a decision the architect or the DB agent put to a person:
// the question, the tickets it affects (Hold those that wait for it), the
// options it saw and the one it recommends (1-based) with its reason. Answer
// is the chosen option, 1-based, 0 while open. TrackerKey is the question
// ticket filed for it, empty until one is. AppliedAt is when the answer was
// applied to its tickets, zero until it is.
//
// An intake review's question has no run (RunID 0): IntakeID is its intake,
// Tickets the intake's epic, Clauses the clauses it is about and Owner who
// answers it, such as product. Its TrackerKey may be set when filed: a
// ticket already asking it, which afm links to rather than files again.
type PersonDecision struct {
	ID          int64
	RunID       int64
	Asker       string
	Kind        string
	Question    string
	Tickets     []string
	Hold        []string
	Options     []string
	Recommended int
	Reason      string
	State       string
	Answer      int
	Note        string
	AnsweredBy  string
	AnsweredAt  time.Time
	TrackerKey  string
	TrackerURL  string
	CreatedAt   time.Time
	AppliedAt   time.Time
	IntakeID    int64
	Clauses     []string
	Owner       string
	// TrackerAnswer is an answer given on TrackerKey that names none of the
	// options, by TrackerAnswerBy, kept for a person to pick from.
	TrackerAnswer   string
	TrackerAnswerBy string
	// TrackerAttempts are the failed tries to file its question, and
	// TrackerRetryAt when the next may run. TrackerError is the last
	// try's error while it has no ticket, or a note on the ticket kept,
	// such as that it read back otherwise.
	TrackerAttempts int
	TrackerRetryAt  time.Time
	TrackerError    string
	// Title is the asker's one-line question, a question ticket's title;
	// empty when Question is short enough to be one (see OneLine).
	Title string
	// Requirement is the requirement the decision would change, and
	// OnlyProductOwner that only the product owner can decide it: the two
	// together file it in the tracker without a person asking.
	Requirement      Requirement
	OnlyProductOwner bool
	// TrackerBecause says why TrackerKey was filed, such as asked.
	TrackerBecause string
	// Actions are the tracker changes its options make, which afm applies
	// once one is chosen; ApplyError is why applying the last answer
	// failed, which reopened it.
	Actions    []TrackerAction
	ApplyError string
	// AppliedBy is the person who marked the answer applied by hand, with
	// AppliedNote; empty when afm applied it.
	AppliedBy   string
	AppliedNote string
}

// Requirement names one clause of a requirements document at a version.
type Requirement struct {
	Document string `json:"document"`
	Version  string `json:"version"`
	Clause   string `json:"clause"`
}

// Complete reports whether r names its document, version and clause.
func (r Requirement) Complete() bool {
	return strings.TrimSpace(r.Document) != "" && strings.TrimSpace(r.Version) != "" && strings.TrimSpace(r.Clause) != ""
}

// String is r as a person reads it, such as "Timeline PRD 1.4, clause 3.2".
func (r Requirement) String() string {
	return fmt.Sprintf("%s %s, clause %s", r.Document, r.Version, r.Clause)
}

// MaxTitle is the most characters a one-line question has: with "Q: " in
// front it stays readable in a tracker's lists.
const MaxTitle = 80

// ErrNoTitle is returned, wrapped, for a one-line question that is missing
// or not one: afm never cuts a question short to make one.
var ErrNoTitle = errors.New("no one-line question")

// CheckTitle reports what keeps t from being a one-line question: one line
// of at most MaxTitle characters, ending "?", without the "Q: " afm adds.
func CheckTitle(t string) error {
	switch n := len([]rune(t)); {
	case strings.TrimSpace(t) == "":
		return fmt.Errorf("%w: it is empty", ErrNoTitle)
	case strings.ContainsAny(t, "\r\n"):
		return fmt.Errorf("%w: %q is more than one line", ErrNoTitle, t)
	case n > MaxTitle:
		return fmt.Errorf("%w: %q is %d characters, at most %d", ErrNoTitle, t, n, MaxTitle)
	case !strings.HasSuffix(t, "?"):
		return fmt.Errorf("%w: %q does not end with ?", ErrNoTitle, t)
	case strings.HasPrefix(t, "Q:"):
		return fmt.Errorf("%w: %q starts with Q:, which afm adds", ErrNoTitle, t)
	}
	return nil
}

// OneLine is d's one-line question: its title, or its question when that
// is one. A decision with neither has none until its asker writes one.
func (d PersonDecision) OneLine() (string, error) {
	if d.Title != "" {
		return d.Title, CheckTitle(d.Title)
	}
	q := strings.TrimSpace(d.Question)
	if CheckTitle(q) != nil {
		return "", fmt.Errorf("%w: decision %d's question is too long for a title, and its asker wrote none", ErrNoTitle, d.ID)
	}
	return q, nil
}

// check reports what is wrong with a decision about to be filed.
func (d PersonDecision) check() error {
	switch {
	case strings.TrimSpace(d.Question) == "":
		return errors.New("a question is required")
	case len(d.Tickets) == 0:
		return errors.New("the tickets it affects are required")
	case len(d.Options) < MinDecisionOptions || len(d.Options) > MaxDecisionOptions:
		return fmt.Errorf("%d options, want %d to %d", len(d.Options), MinDecisionOptions, MaxDecisionOptions)
	case slices.ContainsFunc(d.Options, func(o string) bool { return strings.TrimSpace(o) == "" }):
		return errors.New("an option is empty")
	case d.Recommended < 1 || d.Recommended > len(d.Options):
		return fmt.Errorf("recommended option %d is not one of the %d options", d.Recommended, len(d.Options))
	case strings.TrimSpace(d.Reason) == "":
		return errors.New("the reason for the recommendation is required")
	case d.Kind != "" && !slices.Contains(PersonDecisionKinds(), d.Kind):
		return fmt.Errorf("kind %q is not one of %s", d.Kind, strings.Join(PersonDecisionKinds(), ", "))
	}
	for _, h := range d.Hold {
		if !slices.Contains(d.Tickets, h) {
			return fmt.Errorf("holds %s, which is not one of the tickets it affects", h)
		}
	}
	if err := d.checkActions(); err != nil {
		return err
	}
	return d.checkTracker()
}

// checkTracker reports what is wrong with how a decision would be filed in
// the tracker: a title that is not a one-line question, or one only the
// product owner can decide that names no whole requirement or has no
// one-line question.
func (d PersonDecision) checkTracker() error {
	if d.Title != "" {
		if err := CheckTitle(d.Title); err != nil {
			return err
		}
	}
	if !d.OnlyProductOwner {
		return nil
	}
	if !d.Requirement.Complete() {
		return errors.New("a decision only the product owner can decide names the requirement it would change: document, version and clause")
	}
	if _, err := d.OneLine(); err != nil {
		return fmt.Errorf("a decision only the product owner can decide is filed in the tracker, so it needs a title: %w", err)
	}
	return nil
}

// FilePersonDecision stores a new open decision and returns it with its ID
// and time filled in.
func (s *Store) FilePersonDecision(ctx context.Context, d PersonDecision) (PersonDecision, error) {
	return s.filePersonDecision(ctx, s.db, d)
}

// execer is a database or a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Store) filePersonDecision(ctx context.Context, db execer, d PersonDecision) (PersonDecision, error) {
	what := fmt.Sprintf("file a decision for a person in run %d", d.RunID)
	if d.IntakeID != 0 {
		what = fmt.Sprintf("file a question of intake %d", d.IntakeID)
	}
	if err := d.check(); err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	if d.Hold == nil {
		d.Hold = []string{}
	}
	if d.Clauses == nil {
		d.Clauses = []string{}
	}
	if d.Kind == "" {
		d.Kind = PersonDecisionProduct
	}
	cols, err := jsonColumns(d.Tickets, d.Hold, d.Options, d.Clauses)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	req, err := requirementColumn(d.Requirement)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	acts, err := actionsColumn(d.Actions)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	now := s.now().UTC()
	// An intake's question has no run, and a run's decision no intake: each
	// is NULL rather than 0, which would name no row.
	res, err := db.ExecContext(ctx,
		`INSERT INTO person_decisions (run_id, asker, question, tickets, hold, options, recommended, reason, state, created_at,
		 intake_id, clauses, owner, tracker_key, tracker_url, kind, title, requirement, only_product_owner, actions)
		 VALUES (NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.RunID, d.Asker, d.Question, cols[0], cols[1], cols[2], d.Recommended, d.Reason, PersonDecisionOpen, now.Format(timeLayout),
		d.IntakeID, cols[3], d.Owner, d.TrackerKey, d.TrackerURL, d.Kind, d.Title, req, d.OnlyProductOwner, acts)
	if err != nil {
		return PersonDecision{}, fmt.Errorf("%s: %w", what, err)
	}
	if d.ID, err = res.LastInsertId(); err != nil {
		return PersonDecision{}, fmt.Errorf("%s: read id: %w", what, err)
	}
	d.State, d.CreatedAt = PersonDecisionOpen, now
	return d, nil
}

// RecordIntakeReview keeps an intake review's questions and marks the
// intake reviewed, in one transaction, so a review is kept whole or not at
// all. An intake reviewed already is refused with ErrClosed: its questions
// stand, and a second review would ask them twice.
func (s *Store) RecordIntakeReview(ctx context.Context, intakeID int64, qs []PersonDecision) ([]PersonDecision, error) {
	what := fmt.Sprintf("record intake %d's review", intakeID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE intake_docs SET reviewed_at = ? WHERE id = ? AND reviewed_at = ''`, s.stamp(), intakeID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, errors.Join(s.notReviewable(ctx, intakeID), err)
	}
	filed := make([]PersonDecision, 0, len(qs))
	for _, q := range qs {
		q.RunID, q.IntakeID = 0, intakeID
		d, err := s.filePersonDecision(ctx, tx, q)
		if err != nil {
			return nil, err
		}
		filed = append(filed, d)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return filed, nil
}

// notReviewable says why an intake could not be marked reviewed: there is
// no such intake, or it was reviewed already.
func (s *Store) notReviewable(ctx context.Context, intakeID int64) error {
	d, err := s.GetIntake(ctx, intakeID)
	if err != nil {
		return err
	}
	return fmt.Errorf("intake %d was reviewed at %s: %w", intakeID, d.ReviewedAt.Format(time.RFC3339), ErrClosed)
}

// IntakePersonDecisions returns an intake review's questions, open or
// answered, in the order review asked them.
func (s *Store) IntakePersonDecisions(ctx context.Context, intakeID int64) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list intake %d's questions", intakeID), scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d WHERE d.intake_id = ? ORDER BY d.id`, intakeID)
}

func jsonColumns(lists ...[]string) ([]string, error) {
	out := make([]string, 0, len(lists))
	for _, l := range lists {
		b, err := json.Marshal(l)
		if err != nil {
			return nil, err //nolint:wrapcheck // callers wrap
		}
		out = append(out, string(b))
	}
	return out, nil
}

// requirementColumn is r as stored: empty when it names nothing.
func requirementColumn(r Requirement) (string, error) {
	if r == (Requirement{}) {
		return "", nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode requirement: %w", err)
	}
	return string(b), nil
}

const personDecisionColumns = `d.id, COALESCE(d.run_id, 0), d.asker, d.question, d.tickets, d.hold, d.options, d.recommended, d.reason,
	d.state, d.answer, d.note, d.answered_by, d.answered_at, d.tracker_key, d.tracker_url, d.created_at, d.applied_at,
	COALESCE(d.intake_id, 0), d.clauses, d.owner, d.tracker_answer, d.tracker_answer_by, d.kind,
	d.tracker_attempts, d.tracker_retry_at, d.tracker_error,
	d.title, d.requirement, d.only_product_owner, d.tracker_because, d.actions, d.apply_error, d.applied_by, d.applied_note`

// PersonDecisionByID returns one decision.
func (s *Store) PersonDecisionByID(ctx context.Context, id int64) (PersonDecision, error) {
	d, err := scanPersonDecision(s.db.QueryRowContext(ctx,
		`SELECT `+personDecisionColumns+` FROM person_decisions d WHERE d.id = ?`, id))
	if err != nil {
		return PersonDecision{}, notFound(err, fmt.Sprintf("decision %d", id))
	}
	return d, nil
}

// OpenPersonDecisions returns every run's open decisions, oldest first.
func (s *Store) OpenPersonDecisions(ctx context.Context) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, "list open decisions", scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d WHERE d.state = ? ORDER BY d.id`, PersonDecisionOpen)
}

// TicketPersonDecisions returns every run's decisions, open or answered,
// that affect the ticket key, newest first.
func (s *Store) TicketPersonDecisions(ctx context.Context, key string) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list %s's decisions", key), scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d
		 WHERE EXISTS (SELECT 1 FROM json_each(d.tickets) t WHERE t.value = ?) ORDER BY d.id DESC`, key)
}

// decisionTicketsSQL joins a decision d's tickets to their rows in its run.
const decisionTicketsSQL = `SELECT t.repo FROM json_each(d.tickets) j JOIN tickets t ON t.run_id = d.run_id AND t.key = j.value`

// decisionInReposSQL is true for a decision d one of whose tickets was in
// a repo the run bound twice holds; a decision naming no ticket of its run
// matches on its run's repo r.repo. Repos match whatever their case: a run can hold a repo in lowercase
// while its tickets name it as GitHub does.
const decisionInReposSQL = `(EXISTS (SELECT 1 FROM (` + decisionTicketsSQL + `) dt WHERE dt.repo COLLATE NOCASE IN (` + heldReposSQL + `))
	OR (NOT EXISTS (` + decisionTicketsSQL + `) AND r.repo COLLATE NOCASE IN (` + heldReposSQL + `)))`

// RepoOpenPersonDecisions returns the open decisions of every run about
// tickets in a repo runID holds, oldest first: a ticket held for one in an
// earlier run still waits for it.
func (s *Store) RepoOpenPersonDecisions(ctx context.Context, runID int64) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list open decisions for run %d", runID), scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d JOIN runs r ON r.id = d.run_id
		 WHERE d.state = ? AND `+decisionInReposSQL+` ORDER BY d.id`, PersonDecisionOpen, runID, runID, runID, runID)
}

// RepoUnappliedPersonDecisions returns the answered decisions of every run
// about tickets in a repo runID holds that are not yet applied, oldest
// first.
func (s *Store) RepoUnappliedPersonDecisions(ctx context.Context, runID int64) ([]PersonDecision, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list unapplied decisions for run %d", runID), scanPersonDecision,
		`SELECT `+personDecisionColumns+` FROM person_decisions d JOIN runs r ON r.id = d.run_id
		 WHERE d.state = ? AND d.applied_at = '' AND `+decisionInReposSQL+` ORDER BY d.id`,
		PersonDecisionAnswered, runID, runID, runID, runID)
}

// MarkPersonDecisionApplied records that an answered decision was applied.
// One still open, or applied already, is refused with ErrClosed, so an
// answer is applied once.
func (s *Store) MarkPersonDecisionApplied(ctx context.Context, id int64) error {
	what := fmt.Sprintf("mark decision %d applied", id)
	err := execOne(ctx, s.db, what, `UPDATE person_decisions SET applied_at = ?, apply_error = '' WHERE id = ? AND state = ? AND applied_at = ''`,
		s.now().UTC().Format(timeLayout), id, PersonDecisionAnswered)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%s: open, or applied already: %w", what, ErrClosed)
	}
	return err
}

// MarkPersonDecisionAppliedByHand records that person by already carried
// out an answered decision's answer, with their note, so afm never applies
// it. One still open, or applied already, is refused with ErrClosed.
func (s *Store) MarkPersonDecisionAppliedByHand(ctx context.Context, id int64, by, note string) (PersonDecision, error) {
	what := fmt.Sprintf("mark decision %d applied by hand", id)
	if _, err := s.PersonDecisionByID(ctx, id); err != nil {
		return PersonDecision{}, err
	}
	err := execOne(ctx, s.db, what,
		`UPDATE person_decisions SET applied_at = ?, applied_by = ?, applied_note = ?, apply_error = '' WHERE id = ? AND state = ? AND applied_at = ''`,
		s.now().UTC().Format(timeLayout), by, note, id, PersonDecisionAnswered)
	if errors.Is(err, ErrNotFound) {
		return PersonDecision{}, fmt.Errorf("%s: open, or applied already: %w", what, ErrClosed)
	}
	if err != nil {
		return PersonDecision{}, err
	}
	return s.PersonDecisionByID(ctx, id)
}

// AnswerPersonDecision records the option a person chose, 1-based, with
// their note. A decision already answered is refused with ErrClosed, so the
// first answer stands.
func (s *Store) AnswerPersonDecision(ctx context.Context, id int64, option int, note, by string) (PersonDecision, error) {
	what := fmt.Sprintf("answer decision %d", id)
	d, err := s.PersonDecisionByID(ctx, id)
	if err != nil {
		return PersonDecision{}, err
	}
	if d.State != PersonDecisionOpen {
		return PersonDecision{}, fmt.Errorf("%s: answered by %s with option %d: %w", what, d.AnsweredBy, d.Answer, ErrClosed)
	}
	if option < 1 || option > len(d.Options) {
		return PersonDecision{}, fmt.Errorf("%s: option %d is not one of its %d options", what, option, len(d.Options))
	}
	if strings.TrimSpace(by) == "" {
		return PersonDecision{}, fmt.Errorf("%s: who answered is required", what)
	}
	now := s.now().UTC()
	// The state in the WHERE keeps two answers at once from both landing.
	if err := execOne(ctx, s.db, what,
		`UPDATE person_decisions SET state = ?, answer = ?, note = ?, answered_by = ?, answered_at = ? WHERE id = ? AND state = ?`,
		PersonDecisionAnswered, option, note, by, now.Format(timeLayout), id, PersonDecisionOpen); err != nil {
		if errors.Is(err, ErrNotFound) {
			return PersonDecision{}, fmt.Errorf("%s: %w", what, ErrClosed)
		}
		return PersonDecision{}, err
	}
	d.State, d.Answer, d.Note, d.AnsweredBy, d.AnsweredAt = PersonDecisionAnswered, option, note, by, now
	return d, nil
}

// SetPersonDecisionTicket records the tracker's question ticket for a
// decision and why it was filed, such as asked, clearing the error of any
// failed try before it.
func (s *Store) SetPersonDecisionTicket(ctx context.Context, id int64, key, url, because string) error {
	return execOne(ctx, s.db, fmt.Sprintf("record decision %d's ticket", id),
		`UPDATE person_decisions SET tracker_key = ?, tracker_url = ?, tracker_because = ?, tracker_error = '' WHERE id = ?`,
		key, url, because, id)
}

// SetPersonDecisionTitle keeps the one-line question written for a
// decision, so it can be filed in the tracker. One that is not a one-line
// question is refused with ErrNoTitle.
func (s *Store) SetPersonDecisionTitle(ctx context.Context, id int64, title string) error {
	what := fmt.Sprintf("set decision %d's one-line question", id)
	if err := CheckTitle(title); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return execOne(ctx, s.db, what, `UPDATE person_decisions SET title = ? WHERE id = ?`, title, id)
}

// FailPersonDecisionFiling counts a failed try to file a decision's
// question, keeping its error and when the next try may run.
func (s *Store) FailPersonDecisionFiling(ctx context.Context, id int64, msg string, retryAt time.Time) error {
	return execOne(ctx, s.db, fmt.Sprintf("record decision %d's failed filing", id),
		`UPDATE person_decisions SET tracker_attempts = tracker_attempts + 1, tracker_error = ?, tracker_retry_at = ? WHERE id = ?`,
		msg, retryAt.UTC().Format(timeLayout), id)
}

// NotePersonDecisionTracker keeps a note on a decision's question ticket,
// such as that it read back other than filed.
func (s *Store) NotePersonDecisionTracker(ctx context.Context, id int64, note string) error {
	return execOne(ctx, s.db, fmt.Sprintf("note decision %d's ticket", id),
		`UPDATE person_decisions SET tracker_error = ? WHERE id = ?`, note, id)
}

// SetPersonDecisionTrackerAnswer keeps an answer given on an open
// decision's tracker ticket that names none of its options, and who gave
// it, for a person to pick from. One answered meanwhile is left as it is.
func (s *Store) SetPersonDecisionTrackerAnswer(ctx context.Context, id int64, answer, by string) error {
	err := execOne(ctx, s.db, fmt.Sprintf("keep decision %d's answer from the tracker", id),
		`UPDATE person_decisions SET tracker_answer = ?, tracker_answer_by = ? WHERE id = ? AND state = ?`,
		answer, by, id, PersonDecisionOpen)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func scanPersonDecision(sc scanner) (PersonDecision, error) {
	var d PersonDecision
	var tickets, hold, options, answered, created, applied, clauses, retry, req, acts string
	if err := sc.Scan(&d.ID, &d.RunID, &d.Asker, &d.Question, &tickets, &hold, &options, &d.Recommended, &d.Reason,
		&d.State, &d.Answer, &d.Note, &d.AnsweredBy, &answered, &d.TrackerKey, &d.TrackerURL, &created, &applied,
		&d.IntakeID, &clauses, &d.Owner, &d.TrackerAnswer, &d.TrackerAnswerBy, &d.Kind,
		&d.TrackerAttempts, &retry, &d.TrackerError,
		&d.Title, &req, &d.OnlyProductOwner, &d.TrackerBecause, &acts, &d.ApplyError, &d.AppliedBy, &d.AppliedNote); err != nil {
		return PersonDecision{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	if err := json.Unmarshal([]byte(acts), &d.Actions); err != nil {
		return PersonDecision{}, fmt.Errorf("decision %d's actions: %w", d.ID, err)
	}
	if req != "" {
		if err := json.Unmarshal([]byte(req), &d.Requirement); err != nil {
			return PersonDecision{}, fmt.Errorf("decision %d's requirement: %w", d.ID, err)
		}
	}
	for _, c := range []struct {
		raw string
		to  *[]string
	}{{tickets, &d.Tickets}, {hold, &d.Hold}, {options, &d.Options}, {clauses, &d.Clauses}} {
		if err := json.Unmarshal([]byte(c.raw), c.to); err != nil {
			return PersonDecision{}, fmt.Errorf("decision %d: %w", d.ID, err)
		}
	}
	var err error
	if d.AnsweredAt, err = parseOptionalTime(answered); err != nil {
		return PersonDecision{}, err
	}
	if d.CreatedAt, err = parseTime(created); err != nil {
		return PersonDecision{}, err
	}
	if d.AppliedAt, err = parseOptionalTime(applied); err != nil {
		return PersonDecision{}, err
	}
	if d.TrackerRetryAt, err = parseOptionalTime(retry); err != nil {
		return PersonDecision{}, err
	}
	return d, nil
}
