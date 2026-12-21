package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Event is one entry in a run's event stream: a ticket changing state, a
// question answered, a pull request merged. IDs only grow, so a follower
// resumes from the last ID it saw.
type Event struct {
	ID        int64
	RunID     int64
	Kind      string
	Subject   string // what the event is about, such as a ticket key
	Body      string
	Session   string // the agent session an agent event came from; empty for the rest
	CreatedAt time.Time
}

const eventColumns = `id, run_id, kind, subject, body, session_id, created_at`

// AppendEvent adds an event to a run's stream and returns it with its ID and
// time filled in. The run must exist.
func (s *Store) AppendEvent(ctx context.Context, e Event) (Event, error) {
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, fmt.Sprintf("append %s event in run %d", e.Kind, e.RunID),
		`INSERT INTO events (run_id, kind, subject, body, session_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		e.RunID, e.Kind, e.Subject, e.Body, e.Session, now.Format(timeLayout))
	if err != nil {
		return Event{}, err
	}
	e.ID, e.CreatedAt = id, now
	return e, nil
}

// insertEvent records e in tx, for an event that must commit with the
// change it describes.
func (s *Store) insertEvent(ctx context.Context, tx *sql.Tx, e Event) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (run_id, kind, subject, body, session_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		e.RunID, e.Kind, e.Subject, e.Body, e.Session, s.stamp()); err != nil {
		return fmt.Errorf("append %s event in run %d: %w", e.Kind, e.RunID, err)
	}
	return nil
}

// ListEvents returns a run's events after the given ID, oldest first. Pass 0
// for the whole stream.
func (s *Store) ListEvents(ctx context.Context, runID, afterID int64) ([]Event, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list events in run %d", runID), scanEvent,
		`SELECT `+eventColumns+` FROM events WHERE run_id = ? AND id > ? ORDER BY id`,
		runID, afterID)
}

// ListSubjectEvents returns a run's events about one subject and of the given
// kinds, oldest first, so a caller that needs a few kinds does not read the
// whole stream. No kinds means no events.
func (s *Store) ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	args := []any{runID, subject}
	for _, k := range kinds {
		args = append(args, k)
	}
	marks := strings.Repeat(", ?", len(kinds))[2:]
	return queryAll(ctx, s.db, fmt.Sprintf("list %s events in run %d", subject, runID), scanEvent,
		`SELECT `+eventColumns+` FROM events
		WHERE run_id = ? AND subject = ? AND kind IN (`+marks+`) ORDER BY id`, args...)
}

// RecentEvents returns a run's newest n events, oldest first, so a caller
// after its latest steps does not read the whole stream.
func (s *Store) RecentEvents(ctx context.Context, runID int64, n int) ([]Event, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list recent events in run %d", runID), scanEvent,
		`SELECT `+eventColumns+` FROM (SELECT `+eventColumns+` FROM events WHERE run_id = ? ORDER BY id DESC LIMIT ?) ORDER BY id`,
		runID, n)
}

// ListKindEvents returns a run's events of the given kinds, about any
// subject, oldest first. No kinds means no events.
func (s *Store) ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	args := []any{runID}
	for _, k := range kinds {
		args = append(args, k)
	}
	marks := strings.Repeat(", ?", len(kinds))[2:]
	return queryAll(ctx, s.db, fmt.Sprintf("list %s events in run %d", strings.Join(kinds, ", "), runID), scanEvent,
		`SELECT `+eventColumns+` FROM events WHERE run_id = ? AND kind IN (`+marks+`) ORDER BY id`, args...)
}

// LastSubjectEvent returns a run's newest event about subject of kind, as
// its latest resource sample; ErrNotFound when it has none.
func (s *Store) LastSubjectEvent(ctx context.Context, runID int64, subject, kind string) (Event, error) {
	evs, err := queryAll(ctx, s.db, fmt.Sprintf("last %s event of %s in run %d", kind, subject, runID), scanEvent,
		`SELECT `+eventColumns+` FROM events WHERE run_id = ? AND subject = ? AND kind = ? ORDER BY id DESC LIMIT 1`,
		runID, subject, kind)
	if err != nil {
		return Event{}, err
	}
	if len(evs) == 0 {
		return Event{}, fmt.Errorf("last %s event of %s in run %d: %w", kind, subject, runID, ErrNotFound)
	}
	return evs[0], nil
}

// SubjectEventsAnyRun returns the events of kind about subject from every
// run, oldest first, as a ticket split by one run's plan is split for every
// later plan.
func (s *Store) SubjectEventsAnyRun(ctx context.Context, subject, kind string) ([]Event, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list %s events of %s", kind, subject), scanEvent,
		`SELECT `+eventColumns+` FROM events WHERE subject = ? AND kind = ? ORDER BY id`, subject, kind)
}

// DecisionEvents returns the events of one kind whose JSON body names a
// person decision in decision_id, from every run, oldest first: a decision
// answered after its run ended is applied by a later one.
func (s *Store) DecisionEvents(ctx context.Context, kind string, id int64) ([]Event, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list %s events of decision %d", kind, id), scanEvent,
		`SELECT `+eventColumns+` FROM events
		WHERE kind = ? AND CASE WHEN json_valid(body) THEN json_extract(body, '$.decision_id') END = ? ORDER BY id`, kind, id)
}

// LastEventID returns the ID of a run's newest event, or 0 when it has none,
// so a caller can later list only what came after.
func (s *Store) LastEventID(ctx context.Context, runID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM events WHERE run_id = ?`, runID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("last event in run %d: %w", runID, err)
	}
	return id, nil
}

func scanEvent(sc scanner) (Event, error) {
	var e Event
	var created string
	if err := sc.Scan(&e.ID, &e.RunID, &e.Kind, &e.Subject, &e.Body, &e.Session, &created); err != nil {
		return Event{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if e.CreatedAt, err = parseTime(created); err != nil {
		return Event{}, err
	}
	return e, nil
}
