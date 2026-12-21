package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// afm intake carry added XY-4767 to 7.s9's carriers but no
// command took XY-4773 off. Removing a carrier takes the ticket off the
// clause in the ledger and off the draft that became it, so neither names
// it again; the clauses it still carries stay.
func TestRemoveCarrierTakesATicketOffAClause(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	one, two := "prd-billing@v1.3#4.2.1.s1", "prd-billing@v1.3#4.2.2.s1"
	if err := s.AddExistingTicket(ctx, d.ID, IntakeDraft{ID: "BILL-7", Summary: "Totals", Ticket: "BILL-7", State: "created",
		Criteria: []string{"Sums"}, Clauses: []string{one, two}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCarrier(ctx, one, "BILL-7"); err != nil {
		t.Fatalf("RemoveCarrier: %v", err)
	}
	ledger, _ := s.IntakeLedger(ctx, d.ID)
	if slices.Contains(ledger, LedgerEntry{Clause: one, Ticket: "BILL-7", State: LedgerCarried}) {
		t.Errorf("ledger = %+v; want BILL-7 off %s", ledger, one)
	}
	if !slices.Contains(ledger, LedgerEntry{Clause: one, Ticket: "BILL-12", State: LedgerCarried}) ||
		!slices.Contains(ledger, LedgerEntry{Clause: two, Ticket: "BILL-7", State: LedgerCarried}) {
		t.Errorf("ledger = %+v; want BILL-12 still on %s and BILL-7 still on %s", ledger, one, two)
	}
	ds, _ := s.IntakeDrafts(ctx, d.ID)
	if !slices.Equal(ds[0].Clauses, []string{two}) {
		t.Errorf("draft clauses = %q; want only %s", ds[0].Clauses, two)
	}
	if got, err := s.TicketClauses(ctx, "BILL-7"); err != nil || !slices.Equal(got, []string{two}) {
		t.Errorf("TicketClauses = %q, %v; want %s", got, err, two)
	}
	if err := s.RemoveCarrier(ctx, one, "BILL-7"); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing it again = %v; want ErrNotFound", err)
	}
}
