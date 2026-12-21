package waitgraph

import (
	"strings"
	"testing"
)

func edge(from, to string, k Kind) Edge {
	return Edge{From: from, To: to, Kind: k, Says: "waits for " + to}
}

// A wait that would close a cycle is not added, and Add says the cycle.
func TestAddRefusesACycle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		have  []Edge
		add   Edge
		cycle string
	}{
		{"self", nil, edge("A", "A", Lease), "A>A"},
		{"two", []Edge{edge("A", "B", Hold)}, edge("B", "A", Lease), "B>A A>B"},
		{"three kinds", []Edge{edge("A", "B", Blocker), edge("B", "C", Line)}, edge("C", "A", Lease), "C>A A>B B>C"},
		{"none", []Edge{edge("A", "B", Hold), edge("C", "B", Lease)}, edge("B", "D", Line), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := built(t, c.have)
			if got := hops(g.Add(c.add)); got != c.cycle {
				t.Errorf("cycle %q, want %q", got, c.cycle)
			}
			if c.cycle != "" && g.Has(c.add) {
				t.Errorf("%v added though it closes a cycle", c.add)
			}
			if g.Cycle() != nil {
				t.Errorf("graph has a cycle: %v", g.Cycle())
			}
		})
	}
}

// built is a graph of es, each of which must be added.
func built(t *testing.T, es []Edge) *Graph {
	t.Helper()
	g := New()
	for _, e := range es {
		if cyc := g.Add(e); cyc != nil {
			t.Fatalf("setup %v refused", e)
		}
	}
	return g
}

func hops(es []Edge) string {
	parts := make([]string, len(es))
	for i, e := range es {
		parts[i] = e.From + ">" + e.To
	}
	return strings.Join(parts, " ")
}

// The same wait added twice is kept once.
func TestAddKeepsAWaitOnce(t *testing.T) {
	t.Parallel()
	g := New()
	g.Add(edge("A", "B", Hold))
	g.Add(edge("A", "B", Hold))
	if n := len(g.Edges()); n != 1 {
		t.Errorf("%d edges, want 1", n)
	}
}

// A held ticket's wait reads as a path to the ticket it ends on.
func TestPathText(t *testing.T) {
	t.Parallel()
	g := New()
	g.Add(Edge{From: "A", To: "B", Kind: Lease, Says: "waits for B's lease on api"})
	g.Add(Edge{From: "B", To: "C", Kind: Hold, Says: "waits for C to merge"})
	want := "A waits for B's lease on api, which waits for C to merge"
	if got := PathText(g.Path("A")); got != want {
		t.Errorf("path %q, want %q", got, want)
	}
	if got := PathText(g.PathTo("A", "C")); got != want {
		t.Errorf("path to %q, want %q", got, want)
	}
	if g.PathTo("C", "A") != nil || PathText(nil) != "" {
		t.Error("C does not wait on A")
	}
}

// Free are the tickets that wait on no other.
func TestFree(t *testing.T) {
	t.Parallel()
	g := New()
	g.Add(edge("A", "B", Hold))
	g.Add(edge("B", "C", Lease))
	if got := strings.Join(g.Free([]string{"A", "B", "C", "D"}), " "); got != "C D" {
		t.Errorf("free %q, want C D", got)
	}
}

// Removing a ticket's waits, or the waits on it, frees those behind it.
func TestRemove(t *testing.T) {
	t.Parallel()
	g := New()
	g.Add(edge("A", "B", Hold))
	g.Add(edge("B", "C", Lease))
	g.RemoveWaitsOn("C")
	if g.Has(edge("B", "C", Lease)) {
		t.Error("B still waits on C")
	}
	g.Remove(edge("A", "B", Hold))
	if len(g.Edges()) != 0 {
		t.Errorf("edges left: %v", g.Edges())
	}
	g.Add(edge("A", "B", Hold))
	g.RemoveWaitsOf("A")
	if len(g.Edges()) != 0 {
		t.Errorf("edges left: %v", g.Edges())
	}
}

func contract(from, to string) Edge {
	e := edge(from, to, Line)
	e.Contract = true
	return e
}

// afm ends a lease or a hold; a merge line wait only in a cycle of
// contract waits alone, which the merge line settles; never a blocker.
func TestEndable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cycle []Edge
		want  []bool
	}{
		{"lease and hold", []Edge{edge("A", "B", Lease), edge("B", "A", Hold)}, []bool{true, true}},
		{"blocker", []Edge{edge("A", "B", Blocker), edge("B", "A", Lease)}, []bool{false, true}},
		{"contract cycle", []Edge{contract("A", "B"), contract("B", "A")}, []bool{true, true}},
		{"line without a contract", []Edge{edge("A", "B", Line), contract("B", "A")}, []bool{false, true}},
		{"lines without contracts", []Edge{edge("A", "B", Line), edge("B", "A", Line)}, []bool{false, false}},
		{"line beside a lease", []Edge{contract("A", "B"), edge("B", "A", Lease)}, []bool{false, true}},
		// A uses B's contract, and the tracker says A blocks B: B can never
		// merge first, so the contract's merge order gives way.
		{"contract line against a blocker", []Edge{contract("A", "B"), edge("B", "A", Blocker)}, []bool{true, false}},
	}
	for _, c := range cases {
		for i, e := range c.cycle {
			if got := Endable(c.cycle, e); got != c.want[i] {
				t.Errorf("%s: %v endable %v, want %v", c.name, e, got, c.want[i])
			}
		}
	}
}

// The ticket nearest to merging goes on: a lease or hold before a merge
// line wait, then a green pull request, an open one, one started; a wait
// no one can end is never picked; the tiebreak settles the rest.
func TestNearest(t *testing.T) {
	t.Parallel()
	standing := map[string]Standing{"G": Green, "O": OpenPR, "S": Started, "N": NotStarted, "M": NotStarted}
	p := Policy{Standing: func(k string) Standing { return standing[k] }}
	cases := []struct {
		name  string
		cycle []Edge
		want  string
		ok    bool
	}{
		{"green first", []Edge{edge("O", "G", Lease), edge("G", "O", Lease)}, "G", true},
		{"open before started", []Edge{edge("S", "O", Lease), edge("O", "S", Hold)}, "O", true},
		{"started before not", []Edge{edge("N", "S", Lease), edge("S", "N", Lease)}, "S", true},
		{"skips what cannot end", []Edge{edge("G", "N", Blocker), edge("N", "G", Lease)}, "N", true},
		{"a lease before the merge line", []Edge{contract("G", "N"), edge("N", "G", Lease)}, "N", true},
		{"first on a tie", []Edge{edge("M", "N", Lease), edge("N", "M", Lease)}, "M", true},
		{"none endable", []Edge{edge("G", "N", Blocker), edge("N", "G", Blocker)}, "", false},
	}
	for _, c := range cases {
		e, ok := Nearest(c.cycle, p)
		if ok != c.ok || e.From != c.want {
			t.Errorf("%s: nearest %q %v, want %q %v", c.name, e.From, ok, c.want, c.ok)
		}
	}
	p.Tiebreak = func(_ []Edge, a, b Edge) int { return strings.Compare(b.From, a.From) }
	if e, _ := Nearest([]Edge{edge("M", "N", Lease), edge("N", "M", Lease)}, p); e.From != "N" {
		t.Errorf("tiebreak: nearest %q, want N", e.From)
	}
}

// Wait adds a wait, or, where it would close a cycle, ends the wait of the
// ticket nearest to merging so that one goes on. A cycle afm can end no
// wait of holds its ticket for a person, and that ticket cannot move.
func TestWait(t *testing.T) {
	t.Parallel()
	standing := map[string]Standing{"A": NotStarted, "B": OpenPR, "C": Started}
	p := Policy{Standing: func(k string) Standing { return standing[k] }}

	g := New()
	g.Add(edge("B", "C", Lease))
	g.Add(edge("C", "A", Hold))
	added, broken := g.Wait(edge("A", "B", Lease), p)
	if !added || len(broken) != 1 || !broken[0].OK || hops([]Edge{broken[0].Ended}) != "B>C" {
		t.Errorf("broken %+v added %v, want B>C ended: B has its pull request open", broken, added)
	}
	if g.Cycle() != nil || !g.Has(edge("A", "B", Lease)) {
		t.Errorf("graph %v", g.Edges())
	}

	g = New()
	g.Add(edge("A", "B", Blocker))
	added, broken = g.Wait(edge("B", "A", Blocker), p)
	if added || len(broken) != 1 || broken[0].OK {
		t.Errorf("a cycle of blockers: broken %+v added %v, want one not ended", broken, added)
	}
	if why, stuck := g.Stuck("B"); !stuck || !strings.Contains(why, "B waits for A") {
		t.Errorf("B stuck %v %q, want held for a person", stuck, why)
	}
	if got := g.Movable([]string{"A", "B"}); len(got) != 0 {
		t.Errorf("movable %v, want none: A waits on B, B is held for a person", got)
	}
	g.RemoveWaitsOf("B")
	if _, stuck := g.Stuck("B"); stuck {
		t.Error("B still stuck once it goes on")
	}

	g = New()
	g.Add(edge("A", "C", Lease))
	added, broken = g.Wait(edge("C", "A", Hold), p)
	if added || len(broken) != 1 || hops([]Edge{broken[0].Ended}) != "C>A" {
		t.Errorf("C is nearest and its own wait closes the cycle: broken %+v added %v", broken, added)
	}
}

// A graph survives being written to an event and read back.
func TestEncodeDecode(t *testing.T) {
	t.Parallel()
	g := New()
	g.Add(Edge{From: "A", To: "B", Kind: Lease, Says: "waits for B's lease on api"})
	g.Add(Edge{From: "B", To: "C", Kind: Line, Says: "waits for C in the merge line", Contract: true})
	g.Wait(Edge{From: "D", To: "D", Kind: Blocker}, Policy{Standing: func(string) Standing { return NotStarted }})
	back, err := Decode(g.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if back.Encode() != g.Encode() {
		t.Errorf("read back %s, want %s", back.Encode(), g.Encode())
	}
	if _, stuck := back.Stuck("D"); !stuck {
		t.Error("D's hold for a person lost on the way")
	}
	if _, err := Decode("not json"); err == nil {
		t.Error("bad body read without error")
	}
	if empty, err := Decode(""); err != nil || len(empty.Edges()) != 0 {
		t.Errorf("empty body: %v %v", empty, err)
	}
}
