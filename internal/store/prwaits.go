package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What a ticket's pull request waits on a person for.
const (
	PRWaitReady  = "ready"  // ready to merge
	PRWaitReview = "review" // a review, with nothing for the builder to do
	PRWaitHeld   = "held"   // its ticket is held
	// PRWaitCI is a pull request in review whose CI has not passed on its
	// head, or that afm's QA or review left a must-fix on: it waits on CI
	// and afm, not on a person, so the webhook is not told of it.
	PRWaitCI = "ci"
	// PRWaitStuck is a draft whose CI has passed for a while that afm has
	// not marked ready for review: a person sees why.
	PRWaitStuck = "stuck"
	// PRWaitCircular is a pull request whose merge-order wait is circular:
	// it waits on a ticket held until it merges, and only a person can
	// break that.
	PRWaitCircular = "circular"
	// PRWaitOrder is a pull request that is otherwise ready to merge but
	// whose merge order has it wait for another ticket to merge first, as
	// afm merge would refuse it: it is not listed ready.
	PRWaitOrder = "order"
)

// PRWait is what a ticket's pull request in a run waits on a person for:
// Kind, empty once nothing does, Waits in words, and Since when that kind
// of wait began on Head, the pull request's head commit when known.
// Notified says the webhook was told of this kind of wait.
// Asked are those afm asked to review the pull request, at AskedAt; they
// stay once its wait clears, since afm asks once per pull request. Read is
// what GitHub said of the pull request when the wait was noted.
type PRWait struct {
	RunID     int64
	TicketKey string
	PR        int
	Kind      string
	Waits     string
	Head      string
	Since     time.Time
	Notified  bool
	Asked     []string
	AskedAt   time.Time
	Read      PRRead
}

// PRRead is what afm read of a waiting pull request on GitHub: its review
// decision, whose approvals GitHub dismissed, its title, its page and
// whether it is an open draft. A wait noted without reading GitHub, as a
// held ticket's, has none.
type PRRead struct {
	Review    string
	Dismissed []string
	Title     string
	URL       string
	Draft     bool
}

const prWaitColumns = `ticket_key, pr, kind, waits, head, since, notified, asked, asked_at, review, dismissed, title, url, draft`

// NotePRWait records what the ticket's pull request pr waits on now, its
// head not known; see NotePRWaitAt.
func (s *Store) NotePRWait(ctx context.Context, runID int64, key string, pr int, kind, waits string) (PRWait, error) {
	return s.NotePRWaitAt(ctx, runID, key, pr, "", kind, waits)
}

// NotePRWaitAt is NotePRWaitRead with nothing read of GitHub.
func (s *Store) NotePRWaitAt(ctx context.Context, runID int64, key string, pr int, head, kind, waits string) (PRWait, error) {
	return s.NotePRWaitRead(ctx, runID, key, pr, head, kind, waits, PRRead{})
}

// NotePRWaitRead records what the ticket's pull request pr waits on now, on
// head commit head ("" when not known, which keeps the head recorded). The
// same kind on the same head keeps its Since and updates Waits; another
// kind or a new head starts anew, not notified; a new pull request also
// forgets whom afm asked. An empty kind clears the wait, and with nothing
// recorded records nothing. read replaces what was last read of GitHub.
// It returns the wait as recorded.
func (s *Store) NotePRWaitRead(ctx context.Context, runID int64, key string, pr int, head, kind, waits string, read PRRead) (PRWait, error) {
	what := fmt.Sprintf("note what %s's pull request #%d waits on in run %d", key, pr, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PRWait{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	was, err := scanPRWait(runID, tx.QueryRowContext(ctx,
		`SELECT `+prWaitColumns+` FROM pr_waits WHERE run_id = ? AND ticket_key = ?`, runID, key))
	had := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return PRWait{}, fmt.Errorf("%s: %w", what, err)
	}
	if !had && kind == "" {
		return PRWait{RunID: runID, TicketKey: key, PR: pr}, nil
	}
	next := was
	next.RunID, next.TicketKey, next.Waits, next.Read = runID, key, waits, read
	if !had || was.PR != pr {
		next.Asked, next.AskedAt = nil, time.Time{}
	}
	pushed := head != "" && was.Head != "" && head != was.Head
	if !had || was.PR != pr || was.Kind != kind || pushed {
		next.PR, next.Kind, next.Since, next.Notified = pr, kind, s.now().UTC(), false
	}
	if head != "" {
		next.Head = head
	}
	if kind == "" {
		next.Waits = ""
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO pr_waits (run_id, ticket_key, pr, kind, waits, head, since, notified, asked, asked_at, review, dismissed, title, url, draft)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, ticket_key) DO UPDATE SET pr = excluded.pr, kind = excluded.kind, waits = excluded.waits,
		 head = excluded.head, since = excluded.since, notified = excluded.notified, asked = excluded.asked, asked_at = excluded.asked_at,
		 review = excluded.review, dismissed = excluded.dismissed, title = excluded.title, url = excluded.url, draft = excluded.draft`,
		runID, key, next.PR, next.Kind, next.Waits, next.Head, next.Since.Format(timeLayout), next.Notified,
		strings.Join(next.Asked, ","), formatOptional(next.AskedAt), read.Review, strings.Join(read.Dismissed, ","), read.Title, read.URL, read.Draft)
	if err != nil {
		return PRWait{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return PRWait{}, fmt.Errorf("%s: %w", what, err)
	}
	return next, nil
}

// MarkPRWaitNotified records that the webhook was told of the ticket's
// wait of kind on pull request pr; a wait that has moved on is left alone.
func (s *Store) MarkPRWaitNotified(ctx context.Context, runID int64, key string, pr int, kind string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE pr_waits SET notified = 1 WHERE run_id = ? AND ticket_key = ? AND pr = ? AND kind = ?`,
		runID, key, pr, kind)
	if err != nil {
		return fmt.Errorf("mark %s's pull request #%d notified in run %d: %w", key, pr, runID, err)
	}
	return nil
}

// MarkPRWaitAsked records whom afm asked to review the ticket's pull
// request pr, reporting whether it did: a pull request already asked about
// keeps its first ask, so afm asks once.
func (s *Store) MarkPRWaitAsked(ctx context.Context, runID int64, key string, pr int, asked []string) (bool, error) {
	return s.MarkPRWaitAskedAt(ctx, runID, key, pr, asked, time.Time{}, s.now())
}

// MarkPRWaitAskedAt records whom afm asked at at, replacing the ask made at
// prev (zero for none), and reports whether it did: one whose ask is no
// longer prev was asked by another sweep meanwhile, so it is left alone.
// Asking again is the operator's switch to ask reviewers on a schedule.
func (s *Store) MarkPRWaitAskedAt(ctx context.Context, runID int64, key string, pr int, asked []string, prev, at time.Time) (bool, error) {
	what := fmt.Sprintf("record whom afm asked to review %s's pull request #%d in run %d", key, pr, runID)
	res, err := s.db.ExecContext(ctx,
		`UPDATE pr_waits SET asked = ?, asked_at = ? WHERE run_id = ? AND ticket_key = ? AND pr = ? AND asked_at = ?`,
		strings.Join(asked, ","), formatOptional(at), runID, key, pr, formatOptional(prev))
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n == 1, nil
}

// PRWaits are the run's recorded pull request waits, by ticket, cleared
// ones included.
func (s *Store) PRWaits(ctx context.Context, runID int64) (map[string]PRWait, error) {
	what := fmt.Sprintf("list the pull request waits of run %d", runID)
	rows, err := s.db.QueryContext(ctx, `SELECT `+prWaitColumns+` FROM pr_waits WHERE run_id = ?`, runID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]PRWait{}
	for rows.Next() {
		w, err := scanPRWait(runID, rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out[w.TicketKey] = w
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanPRWait(runID int64, row rowScanner) (PRWait, error) {
	w := PRWait{RunID: runID}
	var since, asked, askedAt, dismissed string
	if err := row.Scan(&w.TicketKey, &w.PR, &w.Kind, &w.Waits, &w.Head, &since, &w.Notified, &asked, &askedAt,
		&w.Read.Review, &dismissed, &w.Read.Title, &w.Read.URL, &w.Read.Draft); err != nil {
		return PRWait{}, err //nolint:wrapcheck // callers say what they read
	}
	var err error
	if w.Since, err = parseTime(since); err != nil {
		return PRWait{}, err
	}
	if asked != "" {
		w.Asked = strings.Split(asked, ",")
	}
	if dismissed != "" {
		w.Read.Dismissed = strings.Split(dismissed, ",")
	}
	if askedAt != "" {
		if w.AskedAt, err = parseTime(askedAt); err != nil {
			return PRWait{}, err
		}
	}
	return w, nil
}

func formatOptional(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}
