package waitgraph

import "testing"

// A wait for a contract to freeze is one afm can end: the waiting ticket
// starts and writes its own contract. In a cycle with any other kind, the
// contract wait is the one ended when it is the only one afm may end, and
// a merge into the cycle never outranks it.
func TestAContractWaitIsEndedToBreakItsCycle(t *testing.T) {
	t.Parallel()
	notStarted := Policy{Standing: func(string) Standing { return NotStarted }}
	cases := []struct {
		name string
		have []Edge
		add  Edge
		want Edge
	}{
		{"contract and contract", []Edge{edge("A", "B", Contract)}, edge("B", "A", Contract), edge("B", "A", Contract)},
		{"contract and blocker", []Edge{edge("A", "B", Contract)}, edge("B", "A", Blocker), edge("A", "B", Contract)},
		{"contract and merge line", []Edge{edge("A", "B", Line)}, edge("B", "A", Contract), edge("B", "A", Contract)},
		{"three contracts", []Edge{edge("A", "B", Contract), edge("B", "C", Contract)}, edge("C", "A", Contract), edge("C", "A", Contract)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := built(t, c.have)
			_, broken := g.Wait(c.add, notStarted)
			if len(broken) == 0 || !broken[0].OK || !broken[0].Ended.same(c.want) {
				t.Fatalf("broken %+v, want %v ended", broken, c.want)
			}
			if _, stuck := g.Stuck(c.add.From); stuck {
				t.Errorf("%s held for a person; afm can end the contract wait", c.add.From)
			}
			if g.Cycle() != nil {
				t.Errorf("graph has a cycle: %v", g.Cycle())
			}
		})
	}
}

// A ticket that merged or closed ends every contract wait on it too.
func TestRemoveWaitsOnEndsContractWaits(t *testing.T) {
	t.Parallel()
	g := built(t, []Edge{edge("A", "B", Contract)})
	g.RemoveWaitsOn("B")
	if g.Has(edge("A", "B", Contract)) {
		t.Error("A still waits for B's contract after B merged")
	}
}
