package tracker

import (
	"reflect"
	"testing"
)

// dropping the links afm wrote for contract waits leaves a ticket
// blocked only by the others, lists one blocked by none of them ready, and
// drops them from the links listed; the set it is made from is left as it
// was.
func TestWithoutDropsTheNamedLinks(t *testing.T) {
	t.Parallel()
	a, b, c := Ticket{Key: "XY-1"}, Ticket{Key: "XY-2"}, Ticket{Key: "XY-3"}
	set := ReadySet{
		Ready:   []Ticket{a},
		Blocked: []Blocked{{Ticket: b, By: []string{"XY-1"}}, {Ticket: c, By: []string{"XY-1", "XY-9"}}},
		Linked:  map[string][]string{"XY-1": {}, "XY-2": {"XY-1"}, "XY-3": {"XY-1", "XY-9"}},
	}
	afms := func(blocker, _ string) bool { return blocker == "XY-1" }
	got := set.Without(afms)
	want := ReadySet{
		Ready:   []Ticket{a, b},
		Blocked: []Blocked{{Ticket: c, By: []string{"XY-9"}}},
		Linked:  map[string][]string{"XY-1": {}, "XY-2": {}, "XY-3": {"XY-9"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Without = %+v, want %+v", got, want)
	}
	if len(set.Ready) != 1 || len(set.Blocked) != 2 || len(set.Linked["XY-3"]) != 2 {
		t.Errorf("the set it came from changed: %+v", set)
	}
}
