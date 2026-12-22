package intake

import (
	"maps"
	"slices"
	"testing"
)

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
	wantKeep := map[string]string{"shop@v1#1.s1": "shop@v2#1.s1", "shop@v1#3.s1": "shop@v2#3.s1", "shop@v1#4.s1": "shop@v2#6.s1"}
	if !maps.Equal(s.Keep, wantKeep) {
		t.Errorf("keep = %v, want %v", s.Keep, wantKeep)
	}
	wantCarry := []Carrying{{Clause: "shop@v2#3.s1", Ticket: "SHOP-2"}, {Clause: "shop@v2#5.s1", Ticket: "SHOP-2"}}
	if !slices.Equal(s.Carry, wantCarry) {
		t.Errorf("carry = %v, want %v", s.Carry, wantCarry)
	}
}
