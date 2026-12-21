package store

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Ticket states the store reads itself. The scheduler's states of the same
// names are these, so the store's queries and the scheduler agree.
const (
	TicketBuilding    = "building"
	TicketInterrupted = "interrupted"
)

// Ticket is a tracker ticket as one run sees it. PR is the pull request
// number, 0 until one is opened. PROpenedAt is when the ticket was first saved
// with a pull request, zero if it has none or an older afm saved it.
// RetriedAt is when a stall gave it a new builder in this run, zero if never.
// Waits is why a ticket not yet started waits, in words, empty once it starts.
// Repo is the repo it is built in, owner/name. MovedTo is the run a
// person's resume moved it to, 0 unless it moved; only MoveTicket sets it.
type Ticket struct {
	RunID      int64
	Key        string
	Repo       string
	State      string
	Waits      string
	Branch     string
	PR         int
	Attempts   int
	StartedAt  time.Time
	PROpenedAt time.Time
	RetriedAt  time.Time
	UpdatedAt  time.Time
	MovedTo    int64
}

// SaveTicket inserts the ticket or, if the run already has that key, replaces
// its fields, keeping the time it started and the time its pull request
// opened. RetriedAt is not saved: only MarkTicketRetried sets it, so a save
// never forgets a retry. An empty Repo takes the run's repo on a new row and
// keeps the stored one on a row that exists. The run must exist.
func (s *Store) SaveTicket(ctx context.Context, t Ticket) error {
	now := s.stamp()
	repo, err := canonRepo(ctx, s.db, t.Repo)
	if err != nil {
		return fmt.Errorf("save ticket %s in run %d: %w", t.Key, t.RunID, err)
	}
	t.Repo = repo
	opened := ""
	if t.PR != 0 {
		opened = now
	}
	// The opening time is taken only when the stored ticket had no pull
	// request, so a later save (the merge) never overwrites it, and a ticket
	// from an older store that already had one stays unknown. A ticket listed
	// queued before it started takes its start time when it leaves the queue,
	// so its time to a pull request leaves out the wait.
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO tickets (run_id, key, state, waits, branch, pr, attempts, updated_at, started_at, pr_opened_at, repo)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(NULLIF(?, ''), (SELECT repo FROM runs WHERE id = ?), ''))
		 ON CONFLICT (run_id, key) DO UPDATE SET
		   state = excluded.state, waits = excluded.waits, branch = excluded.branch, pr = excluded.pr,
		   attempts = excluded.attempts, updated_at = excluded.updated_at,
		   started_at = CASE WHEN tickets.state = 'queued' AND excluded.state <> 'queued' THEN excluded.started_at ELSE tickets.started_at END,
		   pr_opened_at = CASE WHEN tickets.pr = 0 THEN excluded.pr_opened_at ELSE tickets.pr_opened_at END,
		   repo = COALESCE(NULLIF(?, ''), tickets.repo)`,
		t.RunID, t.Key, t.State, t.Waits, t.Branch, t.PR, t.Attempts, now, now, opened, t.Repo, t.RunID, t.Repo)
	if err != nil {
		return fmt.Errorf("save ticket %s in run %d: %w", t.Key, t.RunID, err)
	}
	return nil
}

const ticketColumns = `run_id, key, state, waits, branch, pr, attempts, updated_at, started_at, pr_opened_at, retried_at, repo, moved_to`

// MarkTicketMerged records that a ticket's pull request pr, from branch,
// merged outside the run that held it, moving it to state. Unlike SaveTicket
// it leaves the pull request's opening time alone: afm never saw it open.
func (s *Store) MarkTicketMerged(ctx context.Context, runID int64, key, state, branch string, pr int) error {
	return execOne(ctx, s.db, fmt.Sprintf("mark ticket %s merged in run %d", key, runID),
		`UPDATE tickets SET state = ?, branch = ?, pr = ?, updated_at = ? WHERE run_id = ? AND key = ?`,
		state, branch, pr, s.stamp(), runID, key)
}

// MoveTicket records that run runID's ticket key moved to run to, which
// builds it now, saving it in state: the old run no longer holds it.
func (s *Store) MoveTicket(ctx context.Context, runID int64, key, state string, to int64) error {
	return execOne(ctx, s.db, fmt.Sprintf("move ticket %s from run %d to run %d", key, runID, to),
		`UPDATE tickets SET state = ?, waits = '', moved_to = ?, updated_at = ? WHERE run_id = ? AND key = ?`,
		state, to, s.stamp(), runID, key)
}

// SetTicketWaits records why a ticket waits, leaving the rest of it: a
// ticket in review whose next step waits says why, as one not yet started
// does. An empty waits clears it.
func (s *Store) SetTicketWaits(ctx context.Context, runID int64, key, waits string) error {
	return execOne(ctx, s.db, fmt.Sprintf("set why ticket %s waits in run %d", key, runID),
		`UPDATE tickets SET waits = ?, updated_at = ? WHERE run_id = ? AND key = ?`, waits, s.stamp(), runID, key)
}

// MarkTicketRetried records that a stalled ticket was given a new builder in
// the run, keeping the first time if it was already marked.
func (s *Store) MarkTicketRetried(ctx context.Context, runID int64, key string) error {
	return execOne(ctx, s.db, fmt.Sprintf("mark ticket %s retried in run %d", key, runID),
		`UPDATE tickets SET retried_at = CASE WHEN retried_at = '' THEN ? ELSE retried_at END WHERE run_id = ? AND key = ?`,
		s.stamp(), runID, key)
}

// TicketRetried reports whether the ticket was retried in this run or any
// other run of the same plan (SetRunPlanFrom) where it was built in the
// same repo: a ticket is retried once a plan, not once a run. A new plan,
// made after its criteria changed or a person asked for one, gives it its
// retry again.
func (s *Store) TicketRetried(ctx context.Context, runID int64, key string) (bool, error) {
	repo, err := ticketRepo(ctx, s.db, runID, key)
	if err != nil {
		return false, fmt.Errorf("was ticket %s retried: %w", key, err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tickets t JOIN runs r ON r.id = t.run_id
		 WHERE t.key = ? AND t.retried_at <> '' AND t.repo = ? COLLATE NOCASE
		   AND `+planRoot("r")+` = (SELECT `+planRoot("x")+` FROM runs x WHERE x.id = ?)`,
		key, repo, runID).Scan(&n); err != nil {
		return false, fmt.Errorf("was ticket %s retried in run %d: %w", key, runID, err)
	}
	return n > 0, nil
}

// GetTicket returns one run's ticket, or an error wrapping ErrNotFound.
func (s *Store) GetTicket(ctx context.Context, runID int64, key string) (Ticket, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+ticketColumns+` FROM tickets WHERE run_id = ? AND key = ?`, runID, key)
	t, err := scanTicket(row)
	if err != nil {
		return Ticket{}, notFound(err, fmt.Sprintf("get ticket %s in run %d", key, runID))
	}
	return t, nil
}

// ListTickets returns a run's tickets ordered by key.
func (s *Store) ListTickets(ctx context.Context, runID int64) ([]Ticket, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+ticketColumns+` FROM tickets WHERE run_id = ? ORDER BY key`, runID)
	if err != nil {
		return nil, fmt.Errorf("list tickets in run %d: %w", runID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, fmt.Errorf("list tickets in run %d: %w", runID, err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tickets in run %d: %w", runID, err)
	}
	return out, nil
}

// LatestTicket returns key's row in the newest run that has it, or an
// error wrapping ErrNotFound.
func (s *Store) LatestTicket(ctx context.Context, key string) (Ticket, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+ticketColumns+` FROM tickets WHERE key = ? ORDER BY run_id DESC LIMIT 1`, key)
	t, err := scanTicket(row)
	if err != nil {
		return Ticket{}, notFound(err, "get the latest attempt at "+key)
	}
	return t, nil
}

// TicketInRuns returns key's row in every run where it is in one of
// states, oldest run first.
func (s *Store) TicketInRuns(ctx context.Context, key string, states ...string) ([]Ticket, error) {
	what := "list the runs of " + key
	rows, err := s.db.QueryContext(ctx, `SELECT `+ticketColumns+` FROM tickets WHERE key = ? ORDER BY run_id`, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if slices.Contains(states, t.State) {
			out = append(out, t)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// scanner is the part of *sql.Row and *sql.Rows that scanning needs.
type scanner interface {
	Scan(dest ...any) error
}

func scanTicket(sc scanner) (Ticket, error) {
	var t Ticket
	var updated, started, opened, retried string
	if err := sc.Scan(&t.RunID, &t.Key, &t.State, &t.Waits, &t.Branch, &t.PR, &t.Attempts, &updated, &started, &opened, &retried, &t.Repo, &t.MovedTo); err != nil {
		return Ticket{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if t.UpdatedAt, err = parseTime(updated); err != nil {
		return Ticket{}, err
	}
	if t.StartedAt, err = parseTime(started); err != nil {
		return Ticket{}, err
	}
	if t.PROpenedAt, err = parseOptionalTime(opened); err != nil {
		return Ticket{}, err
	}
	if t.RetriedAt, err = parseOptionalTime(retried); err != nil {
		return Ticket{}, err
	}
	return t, nil
}
