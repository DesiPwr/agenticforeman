package store

import (
	"context"
	"fmt"
)

// CILog is a failed check's whole log, as afm read it for a CI fix round on
// a ticket's pull request PR at commit Head, for the builder to read more
// of than the prompt quotes. Logs are kept per ticket, not per run: the
// pull request outlives the run that opened it.
type CILog struct {
	RunID     int64
	TicketKey string
	PR        int
	Head      string
	Check     string
	JobID     int64
	Log       string
}

// SetCILogs keeps logs as key's failed checks' logs, replacing those of an
// earlier round: a builder reads the checks it is fixing now.
func (s *Store) SetCILogs(ctx context.Context, runID int64, key string, pr int, head string, logs []CILog) error {
	what := fmt.Sprintf("keep the CI logs of %s", key)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ci_logs WHERE ticket_key = ?`, key); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	now := s.stamp()
	for _, l := range logs {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO ci_logs (ticket_key, check_name, run_id, pr, head, job_id, log, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (ticket_key, check_name) DO UPDATE SET job_id = excluded.job_id, log = excluded.log`,
			key, l.Check, runID, pr, head, l.JobID, l.Log, now)
		if err != nil {
			return fmt.Errorf("%s: %s: %w", what, l.Check, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// CILog is key's kept log of check, or an error wrapping ErrNotFound when
// the ticket's last fix round had no such failed check.
func (s *Store) CILog(ctx context.Context, key, check string) (CILog, error) {
	l := CILog{TicketKey: key, Check: check}
	err := s.db.QueryRowContext(ctx,
		`SELECT run_id, pr, head, job_id, log FROM ci_logs WHERE ticket_key = ? AND check_name = ?`, key, check).
		Scan(&l.RunID, &l.PR, &l.Head, &l.JobID, &l.Log)
	if err != nil {
		return CILog{}, notFound(err, fmt.Sprintf("the CI log of %s on %s", check, key))
	}
	return l, nil
}

// CILogChecks names the checks whose logs key has kept, in the order kept.
func (s *Store) CILogChecks(ctx context.Context, key string) ([]string, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list the CI logs of %s", key),
		func(sc scanner) (string, error) {
			var n string
			err := sc.Scan(&n)
			return n, err //nolint:wrapcheck // queryAll says what failed
		},
		`SELECT check_name FROM ci_logs WHERE ticket_key = ? ORDER BY rowid`, key)
}
