package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm intake carry --remove takes a ticket off a clause's carriers; a
// clause left with none shows as uncarried again.
func TestRemovingTheLastCarrierLeavesAClauseUncarried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, id, _ := draftedBackend(t, leftOutWrites())
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: scopeS2, Ticket: "BILL-1", State: "carried"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: scopeS2, Ticket: "BILL-1", State: "carried", Remove: true}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	l, err := b.IntakeLedger(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l.Uncarried, scopeS2) {
		t.Errorf("uncarried = %q; want %s once BILL-1 is off it", l.Uncarried, scopeS2)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: scopeS2, Ticket: "BILL-1", State: "carried", Remove: true}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("removing a carrier it does not have = %v; want ErrNotFound", err)
	}
}
