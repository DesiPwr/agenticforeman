package plan

import (
	"slices"
	"testing"
)

func TestWaitsSayWhichTicketWhichSurfaceAndWhatKind(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "api", Paths: []string{"api/**"}, Contract: "api/openapi.yaml"}, {Name: "tests", Paths: []string{"tests/**"}, Additive: true}}
	p := Derive(surfaces, []Ticket{
		{Key: "A-1", Produces: []string{"api", "tests"}},
		{Key: "A-2", Produces: []string{"api", "tests"}},
		{Key: "A-3", Consumes: []string{"api"}, DependsOn: []string{"X-9"}, BuildsOn: []string{"A-4"}},
		{Key: "A-4", Produces: []string{"tests"}},
	}, nil)
	for key, want := range map[string][]string{
		"A-1": {"Never builds at the same time as A-2: A-1 and A-2 both change the contract api/openapi.yaml of api, and each relies on it as the other leaves it, so they never build at once (a conflict set)"},
		"A-2": {"Never builds at the same time as A-1: A-1 and A-2 both change the contract api/openapi.yaml of api, and each relies on it as the other leaves it, so they never build at once (a conflict set)"},
		"A-3": {
			"Waits for the api contract, which A-1 or A-2 writes (a contract)",
			"Waits for A-4 to merge: it builds on A-4's code (a blocker)",
			"Waits for X-9 to merge: X-9 blocks it in the tracker (a blocker)",
		},
		"A-4": nil,
	} {
		if got := p.Waits(key); !slices.Equal(got, want) {
			t.Errorf("Waits(%s) =\n%q\nwant\n%q", key, got, want)
		}
	}
	if got := p.Waits("Z-1"); got != nil {
		t.Errorf("Waits of a ticket not planned = %q, want none", got)
	}
}

// A tracker blocker closed without its work done never merges, so
// the ticket waits for nothing, and its plan says the blocker was resolved
// without merging. A blocker still open keeps it waiting.
func TestWaitsSayABlockerClosedWithoutWorkWasResolvedWithoutMerging(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "A-1", ClosedBlockers: []string{"Q-1"}},
		{Key: "A-2", DependsOn: []string{"X-9"}, ClosedBlockers: []string{"Q-1"}},
	}, nil)
	if e, _ := p.Ticket("A-1"); !e.Ready() {
		t.Errorf("A-1 waits for %q, want ready", e.WaitsForTickets)
	}
	if e, _ := p.Ticket("A-2"); e.Ready() || !slices.Equal(e.WaitsForTickets, []string{"X-9"}) {
		t.Errorf("A-2 waits for %q, want X-9, still open", e.WaitsForTickets)
	}
	resolved := "Does not wait for Q-1: it was closed in the tracker without its work done, so it was resolved without merging"
	for key, want := range map[string][]string{
		"A-1": {resolved},
		"A-2": {"Waits for X-9 to merge: X-9 blocks it in the tracker (a blocker)", resolved},
	} {
		if got := p.Waits(key); !slices.Equal(got, want) {
			t.Errorf("Waits(%s) =\n%q\nwant\n%q", key, got, want)
		}
	}
}
