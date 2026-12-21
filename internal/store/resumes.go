package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Resume is a person's request to put a held or stalled ticket back in the
// queue, with a note for its builder. RunID is the run it was held in;
// Reason why afm held it; Waits what it still waited for when resumed
// anyway; Session the builder session to resume and Ref the recovery ref
// its work is in, each empty when there is none. TakenBy is the run that
// started it, 0 until one does. Round and PR are set for a tester's QA
// bounce: which bounce of the ticket it is, from 1, and the merged pull
// request sent back; both are 0 for a person's resume.
type Resume struct {
	ID        int64
	RunID     int64
	TicketKey string
	By        string
	Note      string
	Reason    string
	Waits     string
	Session   string
	Ref       string
	CreatedAt time.Time
	TakenBy   int64
	TakenAt   time.Time
	Round     int
	PR        int
}

// RequestResume keeps a resume until a later run of the repo takes it.
func (s *Store) RequestResume(ctx context.Context, r Resume) (Resume, error) {
	what := fmt.Sprintf("ask to resume %s in run %d", r.TicketKey, r.RunID)
	if strings.TrimSpace(r.TicketKey) == "" || strings.TrimSpace(r.By) == "" {
		return Resume{}, fmt.Errorf("%s: a ticket and who asked are required", what)
	}
	if r.Round < 0 || r.PR < 0 {
		return Resume{}, fmt.Errorf("%s: round %d and pull request %d may not be negative", what, r.Round, r.PR)
	}
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO resumes (run_id, ticket_key, requested_by, note, reason, waits, session_id, ref, created_at, round, pr)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RunID, r.TicketKey, r.By, r.Note, r.Reason, r.Waits, r.Session, r.Ref, now.Format(timeLayout), r.Round, r.PR)
	if err != nil {
		return Resume{}, err
	}
	r.ID, r.CreatedAt, r.TakenBy, r.TakenAt = id, now, 0, time.Time{}
	return r, nil
}

const resumeColumns = `x.id, x.run_id, x.ticket_key, x.requested_by, x.note, x.reason, x.waits, x.session_id, x.ref,
	x.created_at, x.taken_by, x.taken_at, x.round, x.pr`

// resumeRepoSQL is the repo of a resume x's ticket in the run it was held
// in: the ticket's row there, else that run's repo.
const resumeRepoSQL = `COALESCE((SELECT t.repo FROM tickets t WHERE t.run_id = x.run_id AND t.key = x.ticket_key),
	(SELECT r.repo FROM runs r WHERE r.id = x.run_id))`

// TakeResume takes the newest resume of key no run has taken, in any run
// where the ticket was in its repo in runID, for runID. Older ones are taken with it, so a ticket resumes
// once for all the requests made before a run started it.
func (s *Store) TakeResume(ctx context.Context, runID int64, key string) (Resume, error) {
	what := fmt.Sprintf("take the resume of %s for run %d", key, runID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Resume{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	repo, err := ticketRepo(ctx, tx, runID, key)
	if err != nil {
		return Resume{}, fmt.Errorf("%s: %w", what, err)
	}
	r, err := scanResume(tx.QueryRowContext(ctx,
		`SELECT `+resumeColumns+` FROM resumes x
		 WHERE x.ticket_key = ? AND x.taken_by = 0 AND `+resumeRepoSQL+` = ? ORDER BY x.id DESC LIMIT 1`, key, repo))
	if err != nil {
		return Resume{}, notFound(err, what)
	}
	now := s.now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE resumes AS x SET taken_by = ?, taken_at = ?
		 WHERE x.ticket_key = ? AND x.taken_by = 0 AND x.id <= ? AND `+resumeRepoSQL+` = ?`,
		runID, now.Format(timeLayout), key, r.ID, repo); err != nil {
		return Resume{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return Resume{}, fmt.Errorf("%s: %w", what, err)
	}
	r.TakenBy, r.TakenAt = runID, now
	return r, nil
}

// ListResumes is every resume of key, in any run, oldest first, taken or
// not. The sweep reads it to bounce a done ticket once and number the next.
func (s *Store) ListResumes(ctx context.Context, key string) ([]Resume, error) {
	what := "list the resumes of " + key
	rows, err := s.db.QueryContext(ctx, `SELECT `+resumeColumns+` FROM resumes x WHERE x.ticket_key = ? ORDER BY x.id`, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []Resume{}
	for rows.Next() {
		r, err := scanResume(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

func scanResume(sc scanner) (Resume, error) {
	var r Resume
	var created, taken string
	if err := sc.Scan(&r.ID, &r.RunID, &r.TicketKey, &r.By, &r.Note, &r.Reason, &r.Waits, &r.Session, &r.Ref,
		&created, &r.TakenBy, &taken, &r.Round, &r.PR); err != nil {
		return Resume{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if r.CreatedAt, err = parseTime(created); err != nil {
		return Resume{}, err
	}
	if r.TakenAt, err = parseOptionalTime(taken); err != nil {
		return Resume{}, err
	}
	return r, nil
}
