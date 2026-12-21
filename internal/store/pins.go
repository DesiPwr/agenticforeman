package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Pin is the machine a person chose for a ticket: while it lasts,
// that machine builds every turn of the ticket and placement never moves
// it. Machine is a worker's name or "conductor". By is who pinned it.
type Pin struct {
	Ticket    string
	Machine   string
	By        string
	CreatedAt time.Time
}

// PinTicket keeps p, replacing any pin its ticket had.
func (s *Store) PinTicket(ctx context.Context, p Pin) error {
	what := fmt.Sprintf("pin %s to %s", p.Ticket, p.Machine)
	if strings.TrimSpace(p.Ticket) == "" || strings.TrimSpace(p.Machine) == "" {
		return fmt.Errorf("%s: a ticket and a machine are required", what)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ticket_pins (ticket_key, machine, pinned_by, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (ticket_key) DO UPDATE SET machine = excluded.machine, pinned_by = excluded.pinned_by, created_at = excluded.created_at`,
		p.Ticket, p.Machine, p.By, s.stamp())
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// UnpinTicket removes key's pin; a ticket with none is left as it is.
func (s *Store) UnpinTicket(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ticket_pins WHERE ticket_key = ?`, key); err != nil {
		return fmt.Errorf("unpin %s: %w", key, err)
	}
	return nil
}

// TicketPin is key's pin, or an error wrapping ErrNotFound when it has none.
func (s *Store) TicketPin(ctx context.Context, key string) (Pin, error) {
	p, err := scanPin(s.db.QueryRowContext(ctx,
		`SELECT ticket_key, machine, pinned_by, created_at FROM ticket_pins WHERE ticket_key = ?`, key))
	if err != nil {
		return Pin{}, notFound(err, "get the pin of "+key)
	}
	return p, nil
}

// ListPins is every pin, by ticket.
func (s *Store) ListPins(ctx context.Context) ([]Pin, error) {
	return queryAll(ctx, s.db, "list the ticket pins", scanPin,
		`SELECT ticket_key, machine, pinned_by, created_at FROM ticket_pins ORDER BY ticket_key`)
}

func scanPin(sc scanner) (Pin, error) {
	var p Pin
	var created string
	if err := sc.Scan(&p.Ticket, &p.Machine, &p.By, &created); err != nil {
		return Pin{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	p.CreatedAt, err = parseTime(created)
	return p, err
}
