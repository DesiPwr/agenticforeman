package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Session is one agent's runtime session. ID is the runtime's own session id
// (for the Claude CLI, the id passed to --resume), so a parked agent can be
// resumed. TicketKey is empty for agents not tied to a ticket, such as the
// architect.
type Session struct {
	ID        string
	RunID     int64
	TicketKey string
	Role      string
	Runtime   string
	CreatedAt time.Time
}

// SaveSession inserts the session or, if the run already has that ID,
// replaces its fields while keeping its creation time. A session resumed in a
// later run gets a record of its own in that run. The run must exist.
func (s *Store) SaveSession(ctx context.Context, sess Session) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, run_id, ticket_key, role, runtime, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, id) DO UPDATE SET
		   ticket_key = excluded.ticket_key, role = excluded.role, runtime = excluded.runtime`,
		sess.ID, sess.RunID, sess.TicketKey, sess.Role, sess.Runtime, s.stamp())
	if err != nil {
		return fmt.Errorf("save session %s: %w", sess.ID, err)
	}
	return nil
}

const sessionColumns = `id, run_id, ticket_key, role, runtime, created_at`

// GetSession returns one run's session with the given ID, or an error
// wrapping ErrNotFound. Another run's session is a miss.
func (s *Store) GetSession(ctx context.Context, runID int64, id string) (Session, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE run_id = ? AND id = ?`, runID, id)
	sess, err := scanSession(row)
	if err != nil {
		return Session{}, notFound(err, fmt.Sprintf("get session %s in run %d", id, runID))
	}
	return sess, nil
}

// ListSessions returns a run's sessions in the order they were created.
func (s *Store) ListSessions(ctx context.Context, runID int64) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE run_id = ? ORDER BY created_at, rowid`, runID)
	if err != nil {
		return nil, fmt.Errorf("list sessions in run %d: %w", runID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("list sessions in run %d: %w", runID, err)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sessions in run %d: %w", runID, err)
	}
	return out, nil
}

// SessionSummary is a session with its turns summed: how many, what they
// used, and when the session last did anything (its start if never).
type SessionSummary struct {
	Session
	Turns   int
	Tokens  Tokens
	EndedAt time.Time
}

// TicketSessions returns a run's sessions on one ticket, in the order they
// started, each with its turns summed.
func (s *Store) TicketSessions(ctx context.Context, runID int64, key string) ([]SessionSummary, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list sessions of %s in run %d", key, runID), scanSummary,
		`SELECT s.id, s.run_id, s.ticket_key, s.role, s.runtime, s.created_at,
			COALESCE(u.turns, 0), COALESCE(u.input, 0), COALESCE(u.cache_write, 0), COALESCE(u.cache_read, 0),
			COALESCE(u.output, 0), COALESCE(u.cost, 0), COALESCE(u.last, ''), COALESCE(e.last, '')
		FROM sessions s
		LEFT JOIN (SELECT session_id, count(*) AS turns, sum(input_tokens) AS input, sum(cache_write_tokens) AS cache_write,
				sum(cache_read_tokens) AS cache_read, sum(output_tokens) AS output, sum(cost_usd) AS cost, max(created_at) AS last
			FROM turn_usage WHERE run_id = ?1 AND session_id != '' GROUP BY session_id) u ON u.session_id = s.id
		LEFT JOIN (SELECT session_id, max(created_at) AS last
			FROM events WHERE run_id = ?1 AND session_id != '' GROUP BY session_id) e ON e.session_id = s.id
		WHERE s.run_id = ?1 AND s.ticket_key = ?2 ORDER BY s.created_at, s.rowid`, runID, key)
}

func scanSummary(sc scanner) (SessionSummary, error) {
	var m SessionSummary
	var created, lastTurn, lastEvent string
	t := &m.Tokens
	if err := sc.Scan(&m.ID, &m.RunID, &m.TicketKey, &m.Role, &m.Runtime, &created,
		&m.Turns, &t.Input, &t.CacheWrite, &t.CacheRead, &t.Output, &t.CostUSD, &lastTurn, &lastEvent); err != nil {
		return SessionSummary{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if m.CreatedAt, err = parseTime(created); err != nil {
		return SessionSummary{}, err
	}
	// Stored times are compared as times: their text drops trailing zeros,
	// so it does not sort.
	m.EndedAt = m.CreatedAt
	for _, v := range []string{lastTurn, lastEvent} {
		at, err := parseOptionalTime(v)
		if err != nil {
			return SessionSummary{}, err
		}
		if at.After(m.EndedAt) {
			m.EndedAt = at
		}
	}
	return m, nil
}

// SessionRecorded reports that some run has a session with the ID, or
// returns an error wrapping ErrNotFound.
func (s *Store) SessionRecorded(ctx context.Context, id string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("find session %s: %w", id, err)
	}
	if n == 0 {
		return false, fmt.Errorf("find session %s: %w", id, ErrNotFound)
	}
	return true, nil
}

// SessionEvents returns up to limit of a session's events of the given kinds
// after an ID, oldest first, in whichever runs it took turns.
func (s *Store) SessionEvents(ctx context.Context, id string, afterID int64, limit int, kinds ...string) ([]Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	args := []any{id, afterID}
	for _, k := range kinds {
		args = append(args, k)
	}
	args = append(args, limit)
	marks := strings.Repeat(", ?", len(kinds))[2:]
	return queryAll(ctx, s.db, "list events of session "+id, scanEvent,
		`SELECT `+eventColumns+` FROM events WHERE session_id = ? AND id > ? AND kind IN (`+marks+`) ORDER BY id LIMIT ?`, args...)
}

func scanSession(sc scanner) (Session, error) {
	var sess Session
	var created string
	if err := sc.Scan(&sess.ID, &sess.RunID, &sess.TicketKey, &sess.Role, &sess.Runtime, &created); err != nil {
		return Session{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if sess.CreatedAt, err = parseTime(created); err != nil {
		return Session{}, err
	}
	return sess, nil
}
