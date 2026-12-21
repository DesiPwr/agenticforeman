package store

import (
	"context"
	"fmt"
	"time"
)

// Message kinds, as the hub's send tool takes them. A blocking message keeps
// its recipient from ending a turn until it is read.
const (
	KindInfo     = "info"
	KindQuestion = "question"
	KindBlocking = "blocking"
)

// Message is one agent-to-agent message inside a run. ReadAt is zero until
// the recipient reads it, and DeliveredAt until a hook hands it over mid-turn.
type Message struct {
	ID          int64
	RunID       int64
	From        string
	To          string
	Kind        string
	Body        string
	CreatedAt   time.Time
	ReadAt      time.Time
	DeliveredAt time.Time
}

// SendMessage stores a message, stamping its send time, and returns it with
// its ID filled in. The run must exist and the kind must be a known one.
func (s *Store) SendMessage(ctx context.Context, m Message) (Message, error) {
	what := fmt.Sprintf("send message in run %d to %s", m.RunID, m.To)
	now := s.now().UTC()
	id, err := insertID(ctx, s.db, what,
		`INSERT INTO messages (run_id, sender, recipient, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.RunID, m.From, m.To, m.Kind, m.Body, now.Format(timeLayout))
	if err != nil {
		return Message{}, err
	}
	m.ID, m.CreatedAt, m.ReadAt, m.DeliveredAt = id, now, time.Time{}, time.Time{}
	return m, nil
}

const messageColumns = `id, run_id, sender, recipient, kind, body, created_at, read_at, delivered_at`

// Inbox returns a run's unread messages to one recipient, oldest first.
func (s *Store) Inbox(ctx context.Context, runID int64, to string) ([]Message, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("inbox of %s in run %d", to, runID), scanMessage,
		`SELECT `+messageColumns+` FROM messages WHERE run_id = ? AND recipient = ? AND read_at = '' ORDER BY id`,
		runID, to)
}

// Undelivered returns a run's unread messages to one recipient that no hook
// has delivered yet, oldest first.
func (s *Store) Undelivered(ctx context.Context, runID int64, to string) ([]Message, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("undelivered messages to %s in run %d", to, runID), scanMessage,
		`SELECT `+messageColumns+` FROM messages WHERE run_id = ? AND recipient = ? AND read_at = '' AND delivered_at = '' ORDER BY id`,
		runID, to)
}

// ListMessages returns every message in a run, oldest first.
func (s *Store) ListMessages(ctx context.Context, runID int64) ([]Message, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list messages in run %d", runID), scanMessage,
		`SELECT `+messageColumns+` FROM messages WHERE run_id = ? ORDER BY id`, runID)
}

// MarkRead marks one of a run's messages read, or returns an error wrapping
// ErrNotFound when the run has no such message.
func (s *Store) MarkRead(ctx context.Context, runID, id int64) error {
	return execOne(ctx, s.db, fmt.Sprintf("mark message %d read in run %d", id, runID),
		`UPDATE messages SET read_at = ? WHERE run_id = ? AND id = ?`, s.stamp(), runID, id)
}

// MarkDelivered records that one of a run's messages was handed to its agent,
// or returns an error wrapping ErrNotFound when the run has no such message.
func (s *Store) MarkDelivered(ctx context.Context, runID, id int64) error {
	return execOne(ctx, s.db, fmt.Sprintf("mark message %d delivered in run %d", id, runID),
		`UPDATE messages SET delivered_at = ? WHERE run_id = ? AND id = ?`, s.stamp(), runID, id)
}

func scanMessage(sc scanner) (Message, error) {
	var m Message
	var created, read, delivered string
	if err := sc.Scan(&m.ID, &m.RunID, &m.From, &m.To, &m.Kind, &m.Body, &created, &read, &delivered); err != nil {
		return Message{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if m.CreatedAt, err = parseTime(created); err != nil {
		return Message{}, err
	}
	if m.ReadAt, err = parseOptionalTime(read); err != nil {
		return Message{}, err
	}
	if m.DeliveredAt, err = parseOptionalTime(delivered); err != nil {
		return Message{}, err
	}
	return m, nil
}
