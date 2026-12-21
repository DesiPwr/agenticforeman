package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Unplaced is a ticket a plan left out because no kept project holds the
// repo it needs: it stays in the tracker's ready state, and Home
// says which repo, until a plan places it. By is who planned.
type Unplaced struct {
	Ticket    string
	Repo      string
	Epic      string
	By        string
	CreatedAt time.Time
}

// KeepUnplaced keeps u, replacing what was kept for its ticket.
func (s *Store) KeepUnplaced(ctx context.Context, u Unplaced) error {
	what := fmt.Sprintf("keep %s as needing repo %s", u.Ticket, u.Repo)
	if strings.TrimSpace(u.Ticket) == "" || strings.TrimSpace(u.Repo) == "" {
		return fmt.Errorf("%s: a ticket and a repo are required", what)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO unplaced_tickets (ticket_key, repo, epic, left_by, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (ticket_key) DO UPDATE SET repo = excluded.repo, epic = excluded.epic, left_by = excluded.left_by, created_at = excluded.created_at`,
		u.Ticket, u.Repo, u.Epic, u.By, s.stamp())
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// ClearUnplaced forgets each of keys a plan placed; a key not kept is
// left as it is.
func (s *Store) ClearUnplaced(ctx context.Context, keys []string) error {
	for _, k := range keys {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM unplaced_tickets WHERE ticket_key = ?`, k); err != nil {
			return fmt.Errorf("forget %s as unplaced: %w", k, err)
		}
	}
	return nil
}

// ListUnplaced is every ticket kept as unplaced, by key.
func (s *Store) ListUnplaced(ctx context.Context) ([]Unplaced, error) {
	return queryAll(ctx, s.db, "list the unplaced tickets", scanUnplaced,
		`SELECT ticket_key, repo, epic, left_by, created_at FROM unplaced_tickets ORDER BY ticket_key`)
}

func scanUnplaced(sc scanner) (Unplaced, error) {
	var u Unplaced
	var created string
	if err := sc.Scan(&u.Ticket, &u.Repo, &u.Epic, &u.By, &created); err != nil {
		return Unplaced{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	u.CreatedAt, err = parseTime(created)
	return u, err
}
