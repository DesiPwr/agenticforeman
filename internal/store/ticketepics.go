package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// SaveTicketEpics keeps each ticket's epic as the tracker reported it, ""
// when it names none, replacing what an earlier read kept.
func (s *Store) SaveTicketEpics(ctx context.Context, epics map[string]string) error {
	what := fmt.Sprintf("keep the epics of %d tickets", len(epics))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	stamp := s.stamp()
	for key, epic := range epics {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO ticket_epics (ticket_key, epic, read_at) VALUES (?, ?, ?)
			 ON CONFLICT (ticket_key) DO UPDATE SET epic = excluded.epic, read_at = excluded.read_at`,
			key, epic, stamp); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", what, err)
	}
	return nil
}

// TicketEpics is the kept epic of each of keys a read kept, by key; keys
// never read are absent.
func (s *Store) TicketEpics(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	what := fmt.Sprintf("read the kept epics of %d tickets", len(keys))
	list, err := json.Marshal(keys)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT ticket_key, epic FROM ticket_epics WHERE ticket_key IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, epic string
		if err := rows.Scan(&key, &epic); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out[key] = epic
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
