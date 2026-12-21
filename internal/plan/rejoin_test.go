package plan

import (
	"slices"
	"testing"
)

// XY-4545 and XY-4546 joined the run before
// afm recorded what was open, so the saved plan made XY-4074, open since
// 6 Dec, wait on them. Told on a later read which pull requests were open as
// each joined, the plan puts the open ones first and makes them wait on
// nothing the joiners write, and says which moves are new.
func TestAPlanToldWhatWasOpenAsTicketsJoinedPutsTheOpenOnesFirst(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "XY-4074", Consumes: []string{"statement-module"}},
		{Key: "XY-4082", Consumes: []string{"db.migrations"}},
		{Key: "XY-4545", Produces: []string{"statement-module", "db.migrations"}},
		{Key: "XY-4546", Produces: []string{"statement-module"}},
	}, nil)
	p.Tickets[0].Branch = "afm/xy-4074"
	if i, j := slices.Index(p.Order, "XY-4074"), slices.Index(p.Order, "XY-4545"); i < j {
		t.Fatalf("order = %v: the fixture should put the joiner first, as the old plan did", p.Order)
	}
	open := map[string][]string{"XY-4545": {"XY-4074", "XY-4082"}, "XY-4546": {"XY-4074"}}
	got, moved := p.WithJoinedAfter(open)
	want := []Moved{{Joiner: "XY-4545", Open: "XY-4074"}, {Joiner: "XY-4545", Open: "XY-4082"}, {Joiner: "XY-4546", Open: "XY-4074"}}
	if !slices.Equal(moved, want) {
		t.Errorf("moved = %+v, want %+v", moved, want)
	}
	for _, k := range []string{"XY-4074", "XY-4082"} {
		if e, _ := got.Ticket(k); len(e.WaitsForContracts) != 0 {
			t.Errorf("%s waits for contracts %v, want none: its pull request was open when the writers joined", k, e.WaitsForContracts)
		}
		if slices.Index(got.Order, k) > slices.Index(got.Order, "XY-4545") {
			t.Errorf("order = %v, want %s before XY-4545", got.Order, k)
		}
	}
	if slices.Index(got.Order, "XY-4074") > slices.Index(got.Order, "XY-4546") {
		t.Errorf("order = %v, want XY-4074 before XY-4546", got.Order)
	}
	if e, _ := got.Ticket("XY-4074"); e.Branch != "afm/xy-4074" {
		t.Errorf("XY-4074's branch = %q, want it kept", e.Branch)
	}
	if again, moved := got.WithJoinedAfter(open); len(moved) != 0 || !slices.Equal(again.Order, got.Order) {
		t.Errorf("told again: moved %+v, order %v; want nothing new", moved, again.Order)
	}
}

// What the plan does not plan, a ticket itself, and moves already recorded
// change nothing.
func TestAPlanToldNothingNewStaysAsItWas(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "A-1", Consumes: []string{"x"}},
		{Key: "A-2", Produces: []string{"x"}, JoinedAfter: []string{"A-1"}},
	}, map[string]bool{"x": true})
	got, moved := p.WithJoinedAfter(map[string][]string{"A-2": {"A-1", "A-2", "B-9"}, "B-8": {"A-1"}})
	if len(moved) != 0 || !slices.Equal(got.Order, p.Order) {
		t.Errorf("moved %+v, order %v; want none, %v", moved, got.Order, p.Order)
	}
}
