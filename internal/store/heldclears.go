package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Kinds of HeldClear.
const (
	ClearSuperseded = "superseded" // a newer attempt took its place
	ClearDismissed  = "dismissed"  // a person dismissed it
)

// HeldClear is a held or stalled ticket taken out of the inbox, with why
// and who: a resume or a newer plan superseded it, or a person dismissed
// it. The ticket keeps its state; only the inbox leaves it out.
type HeldClear struct {
	RunID     int64
	TicketKey string
	Kind      string
	Reason    string
	By        string
	CreatedAt time.Time
}

// ClearHeld keeps c, reporting whether it is new: a ticket already cleared
// in its run keeps its first clear.
func (s *Store) ClearHeld(ctx context.Context, c HeldClear) (bool, error) {
	what := fmt.Sprintf("clear %s from the inbox in run %d", c.TicketKey, c.RunID)
	if strings.TrimSpace(c.TicketKey) == "" || strings.TrimSpace(c.Reason) == "" || strings.TrimSpace(c.By) == "" {
		return false, fmt.Errorf("%s: a ticket, a reason and who cleared it are required", what)
	}
	if c.Kind != ClearSuperseded && c.Kind != ClearDismissed {
		return false, fmt.Errorf("%s: kind %q is not %s or %s", what, c.Kind, ClearSuperseded, ClearDismissed)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO held_clears (run_id, ticket_key, kind, reason, cleared_by, created_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT DO NOTHING`,
		c.RunID, c.TicketKey, c.Kind, c.Reason, c.By, s.stamp())
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n == 1, nil
}

// HeldCleared is each ticket cleared from the inbox in a run, by key.
func (s *Store) HeldCleared(ctx context.Context, runID int64) (map[string]HeldClear, error) {
	what := fmt.Sprintf("list the tickets cleared from the inbox in run %d", runID)
	rows, err := s.db.QueryContext(ctx,
		`SELECT ticket_key, kind, reason, cleared_by, created_at FROM held_clears WHERE run_id = ?`, runID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]HeldClear{}
	for rows.Next() {
		c := HeldClear{RunID: runID}
		var created string
		if err := rows.Scan(&c.TicketKey, &c.Kind, &c.Reason, &c.By, &created); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if c.CreatedAt, err = parseTime(created); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out[c.TicketKey] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
