// Package waitgraph is the one record of every way a ticket waits on
// another: a surface lease, a hold until another merges, the merge line's
// order, a tracker blocker and a wait for a contract another
// writes to freeze. Each used to live in its own code
// and none checked the others, so where two met a cycle could form and
// hold every ticket. The graph refuses a wait that would close a cycle, so
// while every wait goes through it some unfinished ticket can always move.
package waitgraph

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Kind is how one ticket waits on another.
type Kind string

// The ways a ticket waits on another.
const (
	Lease    Kind = "lease"    // a surface lease, or the conflict set, the other holds
	Hold     Kind = "hold"     // held until the other's pull request merges
	Line     Kind = "line"     // behind the other in the merge line
	Blocker  Kind = "blocker"  // the tracker says the other blocks it
	Contract Kind = "contract" // held until a contract the other writes is frozen
)

// Edge is From waiting on To. Says is the wait as a person reads it, with
// no subject: "waits for DEV-2 to merge". Contract marks a merge line wait
// for a contract the other writes.
type Edge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     Kind   `json:"kind"`
	Says     string `json:"says,omitempty"`
	Contract bool   `json:"contract,omitempty"`
}

// same reports whether e and o are one wait, whatever their words.
func (e Edge) same(o Edge) bool { return e.From == o.From && e.To == o.To && e.Kind == o.Kind }

// String is the wait with its subject: "DEV-1 waits for DEV-2 to merge".
func (e Edge) String() string {
	return e.From + " " + cmp.Or(e.Says, fmt.Sprintf("waits on %s (%s)", e.To, e.Kind))
}

// Graph is the waits between tickets, with no cycle, and the tickets held
// for a person because a wait of theirs closed a cycle afm can end no wait
// of (stuck). The zero value is not ready; use New.
type Graph struct {
	out   map[string][]Edge
	stuck map[string]string
}

// New is an empty graph.
func New() *Graph { return &Graph{out: map[string][]Edge{}, stuck: map[string]string{}} }

// Stuck is why key is held for a person, and whether it is.
func (g *Graph) Stuck(key string) (string, bool) {
	why, ok := g.stuck[key]
	return why, ok
}

// Add adds e and returns nil, unless e would close a cycle: then e is not
// added and Add returns the cycle, e first, then the waits from e.To back
// to e.From. A wait already in the graph is kept once.
func (g *Graph) Add(e Edge) []Edge {
	if g.Has(e) {
		return nil
	}
	if e.From == e.To {
		return []Edge{e}
	}
	if back := g.PathTo(e.To, e.From); back != nil {
		return append([]Edge{e}, back...)
	}
	g.out[e.From] = append(g.out[e.From], e)
	return nil
}

// Has reports whether the graph holds e.
func (g *Graph) Has(e Edge) bool {
	return slices.ContainsFunc(g.out[e.From], e.same)
}

// Remove takes e out of the graph.
func (g *Graph) Remove(e Edge) {
	g.out[e.From] = slices.DeleteFunc(g.out[e.From], e.same)
	if len(g.out[e.From]) == 0 {
		delete(g.out, e.From)
	}
}

// RemoveWaitsOf takes out every wait of key: it goes on.
func (g *Graph) RemoveWaitsOf(key string) {
	delete(g.out, key)
	delete(g.stuck, key)
}

// RemoveWaitsOn takes out every wait on key: it merged or closed.
func (g *Graph) RemoveWaitsOn(key string) {
	for from := range g.out {
		for _, k := range []Kind{Lease, Hold, Line, Blocker, Contract} {
			g.Remove(Edge{From: from, To: key, Kind: k})
		}
	}
}

// WaitsOf are key's waits, in the order they were added.
func (g *Graph) WaitsOf(key string) []Edge { return slices.Clone(g.out[key]) }

// Edges are every wait, by the waiting ticket's key.
func (g *Graph) Edges() []Edge {
	var out []Edge
	for _, k := range slices.Sorted(maps.Keys(g.out)) {
		out = append(out, g.out[k]...)
	}
	return out
}

// PathTo are the waits from from to to, directly or through others; nil
// when from does not wait on to.
func (g *Graph) PathTo(from, to string) []Edge {
	seen := map[string]bool{}
	var walk func(k string) []Edge
	walk = func(k string) []Edge {
		if seen[k] {
			return nil
		}
		seen[k] = true
		for _, e := range g.out[k] {
			if e.To == to {
				return []Edge{e}
			}
			if rest := walk(e.To); rest != nil {
				return append([]Edge{e}, rest...)
			}
		}
		return nil
	}
	return walk(from)
}

// Path is key's wait followed to a ticket that waits on nothing: each
// ticket's first wait, in turn. The graph has no cycle, so it ends.
func (g *Graph) Path(key string) []Edge {
	var out []Edge
	for len(g.out[key]) > 0 && len(out) <= len(g.out) {
		e := g.out[key][0]
		out = append(out, e)
		key = e.To
	}
	return out
}

// Free are those of keys that wait on no ticket, in order.
func (g *Graph) Free(keys []string) []string {
	var out []string
	for _, k := range keys {
		if len(g.out[k]) == 0 {
			out = append(out, k)
		}
	}
	return out
}

// Movable are those of keys that can move: they wait on no ticket and are
// not held for a person.
func (g *Graph) Movable(keys []string) []string {
	return slices.DeleteFunc(g.Free(keys), func(k string) bool {
		_, stuck := g.stuck[k]
		return stuck
	})
}

// Cycle is a cycle of waits in the graph, nil when it has none. Add never
// makes one; it is a check that nothing went around it.
func (g *Graph) Cycle() []Edge {
	for _, k := range slices.Sorted(maps.Keys(g.out)) {
		for _, e := range g.out[k] {
			if back := g.PathTo(e.To, e.From); back != nil {
				return append([]Edge{e}, back...)
			}
		}
	}
	return nil
}

// PathText is a path of waits as a person reads it: "DEV-1 waits for
// DEV-2's lease on api, which waits for DEV-3 to merge"; "" for none.
func PathText(path []Edge) string {
	if len(path) == 0 {
		return ""
	}
	says := make([]string, len(path))
	for i, e := range path {
		says[i] = cmp.Or(e.Says, fmt.Sprintf("waits on %s (%s)", e.To, e.Kind))
	}
	return path[0].From + " " + strings.Join(says, ", which ")
}

// Standing is how near a ticket is to merging, nearest first.
type Standing int

// How near a ticket is to merging.
const (
	Green      Standing = iota // its pull request is open and its CI passed
	OpenPR                     // its pull request is open
	Started                    // it has started building
	NotStarted                 // it has not started
)

// Endable reports whether afm can end e, a wait of cycle. A lease it
// releases, and a hold until another merges it lets go, so the held
// ticket builds; a wait for a contract to freeze, as its ticket starts
// and writes its own contract, which the others wait for; a
// merge line wait for a contract, in a cycle of merge line waits alone,
// where the merge line lets the first green on the current base merge
// first, or of merge line waits and tracker blockers, where the
// contract's order gives way to the person's. Not a tracker
// blocker a person set, nor any other merge order only a person can
// change.
func Endable(cycle []Edge, e Edge) bool {
	switch e.Kind {
	case Lease, Hold, Contract:
		return true
	case Line:
		return e.Contract && !slices.ContainsFunc(cycle, func(c Edge) bool { return c.Kind != Line && c.Kind != Blocker })
	case Blocker:
	}
	return false
}

// order is 0 for a wait afm holds itself (a lease, a hold, a contract), 1 for the
// merge line's order: afm ends its own before it changes the merge order.
func order(e Edge) int {
	if e.Kind == Line {
		return 1
	}
	return 0
}

// Policy is how afm picks the wait of a cycle to end. Standing is how
// near each ticket is to merging; Tiebreak, if set, orders two waits of
// tickets standing alike, else the first in the cycle wins.
type Policy struct {
	Standing func(string) Standing
	Tiebreak func(cycle []Edge, a, b Edge) int
}

// Nearest is the wait of cycle afm ends, of those it can end (Endable):
// its own waits before the merge line's, then that of the ticket nearest
// to merging, then p's tiebreak. ok is false when afm can end none.
func Nearest(cycle []Edge, p Policy) (Edge, bool) {
	ends := slices.DeleteFunc(slices.Clone(cycle), func(e Edge) bool { return !Endable(cycle, e) })
	if len(ends) == 0 {
		return Edge{}, false
	}
	slices.SortStableFunc(ends, func(a, b Edge) int {
		c := cmp.Or(cmp.Compare(order(a), order(b)), cmp.Compare(p.Standing(a.From), p.Standing(b.From)))
		if c == 0 && p.Tiebreak != nil {
			c = p.Tiebreak(cycle, a, b)
		}
		return c
	})
	return ends[0], true
}

// Broken is a cycle a wait would have closed, and the wait afm ended for
// it; OK is false when it could end none.
type Broken struct {
	Cycle []Edge
	Ended Edge
	OK    bool
}

// Wait adds e unless it would close a cycle. Then the wait of the cycle's
// ticket nearest to merging ends instead (Nearest), so that one goes on:
// when that is e, e is not added; otherwise the other wait is taken out
// and e tried again, as another path may still close a cycle. When afm
// can end no wait of the cycle, e is not added and e.From is held for a
// person (Stuck), so the graph never shows it free to move. broken are
// the cycles met, in turn.
func (g *Graph) Wait(e Edge, p Policy) (added bool, broken []Broken) {
	for {
		cycle := g.Add(e)
		if cycle == nil {
			return true, broken
		}
		w, ok := Nearest(cycle, p)
		broken = append(broken, Broken{Cycle: cycle, Ended: w, OK: ok})
		if !ok {
			g.stuck[e.From] = PathText(cycle)
			return false, broken
		}
		if w.same(e) {
			return false, broken
		}
		g.Remove(w)
	}
}

// encoded is the graph as an event body holds it.
type encoded struct {
	Edges []Edge            `json:"edges"`
	Stuck map[string]string `json:"stuck,omitempty"`
}

// Encode is the graph as an event body.
func (g *Graph) Encode() string {
	b, err := json.Marshal(encoded{Edges: slices.Concat([]Edge{}, g.Edges()), Stuck: g.stuck})
	if err != nil {
		// Plain strings and booleans; Marshal cannot fail on them.
		return `{"edges":[]}`
	}
	return string(b)
}

// Decode reads a graph Encode wrote; an empty body is an empty graph.
func Decode(body string) (*Graph, error) {
	g := New()
	if body == "" {
		return g, nil
	}
	var enc encoded
	if err := json.Unmarshal([]byte(body), &enc); err != nil {
		return nil, fmt.Errorf("read a wait graph: %w", err)
	}
	for _, e := range enc.Edges {
		g.Add(e)
	}
	maps.Copy(g.stuck, enc.Stuck)
	return g, nil
}
