package store

import (
	"context"
	"fmt"
)

// RunStart is how a run started: Options are the run options as the app
// encoded them, kept whole, so the run can be continued with them once it
// stopped. OnServerStart says the server continues it when it next starts,
// as when the server itself stopped it.
type RunStart struct {
	RunID         int64
	Options       string
	OnServerStart bool
}

// SetRunStart keeps the options a run started with, replacing any kept
// before and leaving its mark alone. The run must exist.
func (s *Store) SetRunStart(ctx context.Context, runID int64, options string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO run_starts (run_id, options) VALUES (?, ?)
		 ON CONFLICT (run_id) DO UPDATE SET options = excluded.options`, runID, options)
	if err != nil {
		return fmt.Errorf("keep how run %d started: %w", runID, err)
	}
	return nil
}

// RunStart is how a run started, or an error wrapping ErrNotFound when an
// older afm started it without keeping its options.
func (s *Store) RunStart(ctx context.Context, runID int64) (RunStart, error) {
	rs := RunStart{RunID: runID}
	err := s.db.QueryRowContext(ctx, `SELECT options, on_server_start FROM run_starts WHERE run_id = ?`, runID).
		Scan(&rs.Options, &rs.OnServerStart)
	if err != nil {
		return RunStart{}, notFound(err, fmt.Sprintf("get how run %d started", runID))
	}
	return rs, nil
}

// MarkContinueOnStart says whether the server continues the run when it
// next starts, or returns an error wrapping ErrNotFound when the run has no
// start kept.
func (s *Store) MarkContinueOnStart(ctx context.Context, runID int64, on bool) error {
	return execOne(ctx, s.db, fmt.Sprintf("mark run %d to continue on start", runID),
		`UPDATE run_starts SET on_server_start = ? WHERE run_id = ?`, on, runID)
}

// RunsToContinue are the runs a server continues as it starts, oldest
// first: those still recorded as running, since no server builds them now,
// and stopped ones marked to continue.
func (s *Store) RunsToContinue(ctx context.Context) ([]Run, error) {
	ids, err := queryAll(ctx, s.db, "list runs to continue", scanID,
		`SELECT id FROM runs WHERE state = ?
		    OR (state = ? AND id IN (SELECT run_id FROM run_starts WHERE on_server_start = 1))
		 ORDER BY id`, RunRunning, RunStopped)
	if err != nil {
		return nil, err
	}
	return s.getRuns(ctx, ids)
}

// LatestTicketElsewhere is key's row in the newest run other than runID
// where it was in the repo it is in there, or an error wrapping ErrNotFound.
// A new run reads it to take up the pull request an earlier one left open.
func (s *Store) LatestTicketElsewhere(ctx context.Context, runID int64, key string) (Ticket, error) {
	what := fmt.Sprintf("%s in a run before %d", key, runID)
	repo, err := ticketRepo(ctx, s.db, runID, key)
	if err != nil {
		return Ticket{}, fmt.Errorf("%s: %w", what, err)
	}
	t, err := scanTicket(s.db.QueryRowContext(ctx,
		`SELECT `+ticketColumns+` FROM tickets WHERE key = ? AND run_id != ? AND repo = ? COLLATE NOCASE ORDER BY run_id DESC LIMIT 1`,
		key, runID, repo))
	if err != nil {
		return Ticket{}, notFound(err, what)
	}
	return t, nil
}

// LatestTicketInAnotherRun is key's row in the newest run other than runID,
// in any repo, or an error wrapping ErrNotFound. A run reads it to know
// where a blocker of one of its tickets is being built.
func (s *Store) LatestTicketInAnotherRun(ctx context.Context, runID int64, key string) (Ticket, error) {
	what := fmt.Sprintf("%s in a run other than %d", key, runID)
	t, err := scanTicket(s.db.QueryRowContext(ctx,
		`SELECT `+ticketColumns+` FROM tickets WHERE key = ? AND run_id != ? ORDER BY run_id DESC LIMIT 1`, key, runID))
	if err != nil {
		return Ticket{}, notFound(err, what)
	}
	return t, nil
}
