package plan

import (
	"slices"
	"testing"
)

// A ticket's tracker blockers are those its own tracker links
// gave it at planning, not those it builds on, and none for a split part,
// which carries the blockers of the ticket it was split from.
func TestTrackerBlockersAreTheTicketsOwnLinks(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "A-1"},
		{Key: "A-2", DependsOn: []string{"A-1", "X-9"}, BuildsOn: []string{"A-1", "A-4"}},
		{Key: "A-4"},
		{Key: "A-5", DependsOn: []string{"X-9"}},
	}, nil)
	p.Splits = []Split{{Key: "A-3", Parts: []SplitPart{{Key: "A-5"}}}}
	for key, want := range map[string][]string{"A-1": nil, "A-2": {"X-9"}, "A-5": nil, "Z-1": nil} {
		if got := p.TrackerBlockers(key); !slices.Equal(got, want) {
			t.Errorf("TrackerBlockers(%s) = %q, want %q", key, got, want)
		}
	}
}

// A tracker blocker whose link was removed leaves the ticket's
// plan entry, so neither its start nor its merge waits for it, and the
// plan records it; the plan it is made from is left as it was.
func TestWithoutBlockerDropsItFromThePlanEntry(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "XY-4743", DependsOn: []string{"XY-4745"}},
		{Key: "XY-4745", DependsOn: []string{"XY-4743", "XY-1"}, BuildsOn: []string{"XY-1"}},
		{Key: "XY-1"},
	}, nil)
	got, ok := p.WithoutBlocker("XY-4745", "XY-4743")
	if !ok {
		t.Fatal("WithoutBlocker refused XY-4743, a tracker blocker of XY-4745")
	}
	e, _ := got.Ticket("XY-4745")
	if !slices.Equal(e.DependsOn, []string{"XY-1"}) || !slices.Equal(e.WaitsForTickets, []string{"XY-1"}) {
		t.Errorf("XY-4745 depends on %q and waits for %q, want XY-1 alone", e.DependsOn, e.WaitsForTickets)
	}
	if slices.Contains(got.MergesAfter("XY-4745"), "XY-4743") || !slices.Contains(got.MergesAfter("XY-4743"), "XY-4745") {
		t.Errorf("merges after: XY-4745 %q, XY-4743 %q; want XY-4743 after XY-4745 alone", got.MergesAfter("XY-4745"), got.MergesAfter("XY-4743"))
	}
	if !slices.Equal(got.Unlinked, []Unlink{{Ticket: "XY-4745", Blocker: "XY-4743"}}) {
		t.Errorf("unlinked = %+v, want XY-4745's link to XY-4743 recorded", got.Unlinked)
	}
	if before, _ := p.Ticket("XY-4745"); len(before.DependsOn) != 2 {
		t.Errorf("the plan it came from changed: %q", before.DependsOn)
	}
	for _, tt := range [][2]string{{"XY-4745", "XY-1"}, {"XY-4745", "XY-9"}, {"XY-9", "XY-1"}} {
		if _, ok := got.WithoutBlocker(tt[0], tt[1]); ok {
			t.Errorf("WithoutBlocker(%s, %s) = ok, want refused: not a tracker blocker", tt[0], tt[1])
		}
	}
}
