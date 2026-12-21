package store

import (
	"context"
	"fmt"
	"strings"
)

// PlacedTicket is a ticket with the body of its run's last event of the
// placing kind for it, "" when it was never placed.
type PlacedTicket struct {
	Ticket
	Placed string
}

// PlacedTickets are repo's tickets in any of states, across every run, oldest
// run first, each with its last event of kind in its own run: placement reads
// from them how each machine built the repo before.
func (s *Store) PlacedTickets(ctx context.Context, repo, kind string, states ...string) ([]PlacedTicket, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := []any{kind, repo}
	for _, st := range states {
		args = append(args, st)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(states)), ", ")
	q := `SELECT ` + ticketColumns + `, COALESCE((SELECT e.body FROM events e
		WHERE e.run_id = tickets.run_id AND e.subject = tickets.key AND e.kind = ? ORDER BY e.id DESC LIMIT 1), '')
		FROM tickets WHERE repo = ? AND state IN (` + marks + `) ORDER BY run_id, key`
	return queryAll(ctx, s.db, fmt.Sprintf("list the placed tickets of %s", repo), scanPlacedTicket, q, args...)
}

func scanPlacedTicket(sc scanner) (PlacedTicket, error) {
	var p PlacedTicket
	t, err := scanTicket(placedScanner{sc: sc, placed: &p.Placed})
	p.Ticket = t
	return p, err
}

// placedScanner hands scanTicket the ticket's columns and keeps the last
// one, the placed event's body, for itself.
type placedScanner struct {
	sc     scanner
	placed *string
}

func (p placedScanner) Scan(dest ...any) error {
	return p.sc.Scan(append(dest, p.placed)...) //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
}
