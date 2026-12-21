package store

import (
	"context"
	"errors"
	"testing"
)

// A pin keeps a ticket on one machine until it is removed: a new
// pin replaces the old, and a ticket with none is a miss, never an empty
// pin.
func TestATicketPinIsKeptReplacedAndRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.TicketPin(ctx, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pin of an unpinned ticket: err = %v; want ErrNotFound", err)
	}
	for _, p := range []Pin{{Ticket: "DEV-1", Machine: "ann-mbp", By: "ann"}, {Ticket: "DEV-1", Machine: "conductor", By: "bob"},
		{Ticket: "DEV-2", Machine: "bo-mini", By: "ann"}} {
		if err := s.PinTicket(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.TicketPin(ctx, "DEV-1")
	if err != nil || got.Machine != "conductor" || got.By != "bob" || got.CreatedAt.IsZero() {
		t.Fatalf("pin of DEV-1 = %+v, %v; want the newer pin to the conductor, by bob", got, err)
	}
	all, err := s.ListPins(ctx)
	if err != nil || len(all) != 2 || all[0].Ticket != "DEV-1" || all[1].Machine != "bo-mini" {
		t.Fatalf("pins = %+v, %v; want DEV-1 then DEV-2", all, err)
	}
	if err := s.UnpinTicket(ctx, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TicketPin(ctx, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("pin after removing it: err = %v; want ErrNotFound", err)
	}
	if err := s.UnpinTicket(ctx, "DEV-9"); err != nil {
		t.Errorf("removing a pin never set: %v; want nothing to do", err)
	}
	if err := s.PinTicket(ctx, Pin{Ticket: "DEV-3"}); err == nil {
		t.Error("a pin with no machine was kept")
	}
}
