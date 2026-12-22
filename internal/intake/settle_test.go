package intake

import (
	"maps"
	"slices"
	"testing"
)

// A symbol that changes what a clause means is not a change of wording: it
// is left to propose, changed, added or removed. A change of form still is.
func TestSettleAsksForWorkWhenASymbolChangesTheMeaning(t *testing.T) {
	t.Parallel()
	tests := []struct {
		old, upd string
		work     bool
	}{
		{"Orders > 5 ship free.", "Orders < 5 ship free.", true},
		{"Orders >= 5 ship free.", "Orders > 5 ship free.", true},
		{"Alert when stock != 0.", "Alert when stock = 0.", true},
		{"Store at -10 degrees.", "Store at 10 degrees.", true},
		{"Refunds of (-$5) are shown.", "Refunds of ($5) are shown.", true},
		{"Charge 5% tax.", "Charge 5 tax.", true},
		{"Charge $100.", "Charge €100.", true},
		{"Add +1 day.", "Add 1 day.", true},
		{"Wait 5-10 days.", "Wait 5 10 days.", true},
		{"Split 1/2 each.", "Split 1 2 each.", true},
		{"Charge 1.5 units.", "Charge 1, 5 units.", true},
		{"Width is 2 * 3.", "Width is 2 3.", true},
		{"Payment takes cards.", "payment takes  **Cards**!", false},
		{"Totals are shown - with tax.", "Totals are shown, with tax.", false},
		{"Send e-mail.", "Send e mail", false},
		{"Keep it below −10.", "Keep it below -10", false},
		{"Wait 5-10 days.", "Wait 5 – 10 days.", false},
	}
	for _, tt := range tests {
		old := []Clause{{Requirement: "1", Sentence: 1, Text: tt.old}}
		upd := []Clause{{Requirement: "1", Sentence: 1, Text: tt.upd}}
		carriers := map[string][]string{"shop@v1#1.s1": {"SHOP-1"}}
		rest, s := Settle("shop", "1", "2", Diff(old, upd), carriers)
		if got := len(rest.Changed) == 1; got != tt.work || (len(s.Why) == 0) != tt.work {
			t.Errorf("%q -> %q: asks for work = %v (why %v), want %v", tt.old, tt.upd, got, s.Why, tt.work)
		}
	}
}

// A clause that now says what another ticket carries does not take its own
// ticket with it: that ticket's statement is gone, unless the new version
// still makes it elsewhere, where the ticket follows it.
func TestSettleKeepsAReplacedStatementsTicketsOff(t *testing.T) {
	t.Parallel()
	cl := func(req, text string) Clause { return Clause{Requirement: req, Sentence: 1, Text: text} }
	old := []Clause{cl("1", "Show tax."), cl("2", "Pay by card.")}
	carriers := map[string][]string{"shop@v1#1.s1": {"T1"}, "shop@v1#2.s1": {"T2"}}

	rest, s := Settle("shop", "1", "2", Diff(old, []Clause{cl("1", "Pay by card."), cl("2", "Pay by card.")}), carriers)
	if len(rest.Removed) != 1 || rest.Removed[0].Text != "Show tax." || len(rest.Changed) != 0 {
		t.Errorf("left to propose = %+v, want T1's statement removed", rest)
	}
	if to, moved := s.Keep["shop@v1#1.s1"]; moved {
		t.Errorf("T1's entry moved to %s, want it left on the old clause", to)
	}
	if !slices.Equal(s.Replaced["shop@v2#1.s1"], []string{"T1"}) {
		t.Errorf("replaced = %v, want T1", s.Replaced)
	}

	swapped := []Clause{cl("1", "Pay by card."), cl("2", "Show tax.")}
	rest, s = Settle("shop", "1", "2", Diff(old, swapped), carriers)
	want := map[string]string{"shop@v1#1.s1": "shop@v2#2.s1", "shop@v1#2.s1": "shop@v2#1.s1"}
	if len(rest.Removed)+len(rest.Changed)+len(rest.Added) != 0 || !maps.Equal(s.Keep, want) {
		t.Errorf("swapped: left %+v, keep %v; want nothing left and each ticket following its statement", rest, s.Keep)
	}
}

// Only what has to be built is left to propose: a change of form, a
// statement a ticket already carries and a statement that only moved are not.
func TestSettle(t *testing.T) {
	t.Parallel()
	cl := func(req, text string) Clause { return Clause{Requirement: req, Sentence: 1, Text: text} }
	old := []Clause{cl("1", "Carts hold items."), cl("2", "Pay by card."), cl("3", "Show tax."), cl("4", "Send a receipt.")}
	upd := []Clause{cl("1", "carts hold items"), cl("2", "Pay by card."), cl("3", "Pay by card."), cl("5", "Pay by card."),
		cl("6", "Send a receipt."), cl("7", "Export orders.")}
	rest, s := Settle("shop", "1", "2", Diff(old, upd), map[string][]string{"shop@v1#2.s1": {"SHOP-2"}})

	left := []string{}
	for _, c := range rest.Added {
		left = append(left, c.Requirement)
	}
	// Requirement 6 moved from 4, which no ticket carried, so it still needs one.
	if len(rest.Changed)+len(rest.Removed) != 0 || !slices.Equal(left, []string{"6", "7"}) {
		t.Errorf("left to propose = %+v, want requirements 6 and 7 added", rest)
	}
	wantKeep := map[string]string{"shop@v1#1.s1": "shop@v2#1.s1", "shop@v1#4.s1": "shop@v2#6.s1"}
	if !maps.Equal(s.Keep, wantKeep) {
		t.Errorf("keep = %v, want %v", s.Keep, wantKeep)
	}
	wantCarry := []Carrying{{Clause: "shop@v2#3.s1", Ticket: "SHOP-2"}, {Clause: "shop@v2#5.s1", Ticket: "SHOP-2"}}
	if !slices.Equal(s.Carry, wantCarry) {
		t.Errorf("carry = %v, want %v", s.Carry, wantCarry)
	}
}
