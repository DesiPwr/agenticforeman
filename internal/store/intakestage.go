package store

import (
	"cmp"
	"context"
	"fmt"
	"time"
)

// SetIntakeStage records the stage an intake's agents are at, from now,
// and the error a failed stage ended with. An empty stage means they are
// not at work. An unknown intake wraps ErrNotFound.
func (s *Store) SetIntakeStage(ctx context.Context, id int64, stage, failure string) error {
	return execOne(ctx, s.db, fmt.Sprintf("set intake %d's stage to %q", id, stage),
		`UPDATE intake_docs SET stage = ?, stage_at = ?, stage_error = ? WHERE id = ?`, stage, s.stamp(), failure, id)
}

// MoveIntakeStage records an intake's stage as SetIntakeStage does, with
// the stage event body that tells its followers, and returns the event.
// Both are written in one transaction, so a reader never sees the stage
// moved without its event.
func (s *Store) MoveIntakeStage(ctx context.Context, id int64, stage, failure, body string) (IntakeEvent, error) {
	what := fmt.Sprintf("move intake %d's stage to %q", id, stage)
	now := s.now().UTC()
	stamp := now.Format(timeLayout)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntakeEvent{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE intake_docs SET stage = ?, stage_at = ?, stage_error = ? WHERE id = ?`, stage, stamp, failure, id)
	if err != nil {
		return IntakeEvent{}, fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return IntakeEvent{}, fmt.Errorf("%s: %w", what, cmp.Or(err, ErrNotFound))
	}
	e := IntakeEvent{IntakeID: id, Kind: "intake_stage", Body: body, CreatedAt: now}
	res, err = tx.ExecContext(ctx, `INSERT INTO intake_events (doc_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, e.Kind, e.Subject, e.Body, stamp)
	if err != nil {
		return IntakeEvent{}, fmt.Errorf("%s: event: %w", what, err)
	}
	if e.ID, err = res.LastInsertId(); err != nil {
		return IntakeEvent{}, fmt.Errorf("%s: read event id: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return IntakeEvent{}, fmt.Errorf("%s: %w", what, err)
	}
	return e, nil
}

// IntakeEvent is one entry in an intake's event stream: its stage moving,
// or a line or tool call from one of its agents. IDs only grow, so a
// follower resumes from the last ID it saw.
type IntakeEvent struct {
	ID        int64
	IntakeID  int64
	Kind      string
	Subject   string // the agent's role, or empty for the intake itself
	Body      string
	CreatedAt time.Time
}

// AppendIntakeEvent adds an event to an intake's stream and returns it
// with its ID and time filled in.
func (s *Store) AppendIntakeEvent(ctx context.Context, e IntakeEvent) (IntakeEvent, error) {
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, fmt.Sprintf("append %s event to intake %d", e.Kind, e.IntakeID),
		`INSERT INTO intake_events (doc_id, kind, subject, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		e.IntakeID, e.Kind, e.Subject, e.Body, now.Format(timeLayout))
	if err != nil {
		return IntakeEvent{}, err
	}
	e.ID, e.CreatedAt = id, now
	return e, nil
}

// ListIntakeEvents returns an intake's events after the given ID, oldest
// first. Pass 0 for the whole stream.
func (s *Store) ListIntakeEvents(ctx context.Context, id, afterID int64) ([]IntakeEvent, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list intake %d's events", id), scanIntakeEvent,
		`SELECT id, doc_id, kind, subject, body, created_at FROM intake_events WHERE doc_id = ? AND id > ? ORDER BY id`, id, afterID)
}

func scanIntakeEvent(sc scanner) (IntakeEvent, error) {
	var e IntakeEvent
	var created string
	if err := sc.Scan(&e.ID, &e.IntakeID, &e.Kind, &e.Subject, &e.Body, &created); err != nil {
		return IntakeEvent{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	e.CreatedAt, err = parseTime(created)
	return e, err
}
