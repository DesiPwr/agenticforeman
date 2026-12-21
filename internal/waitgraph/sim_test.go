package waitgraph

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// The simulation drives many random runs: tickets sharing surfaces, tracker
// blockers, holds until another merges, the merge line's order, pull
// requests opening and going green, merges and restarts that drop every
// lease and take them again in a new order. It keeps the waits the run
// has and, as the scheduler does each poll, builds the graph from them
// through Wait with afm's policy (Endable, Nearest); a wait afm ends is
// gone, as afm acted on it. After every step the graph has no cycle and,
// while a ticket is unfinished, at least one can move; at the end,
// letting the tickets that can move go merges every one.
func TestSimulationNeverDeadlocks(t *testing.T) {
	t.Parallel()
	runs, steps := 400, 120
	if testing.Short() {
		runs = 50
	}
	for seed := range runs {
		s := newSim(uint64(seed))
		for step := range steps {
			s.step()
			if err := s.check(); err != nil {
				t.Fatalf("seed %d step %d (%s): %v\n%s", seed, step, s.last, err, s.dump())
			}
		}
		if err := s.drain(); err != nil {
			t.Fatalf("seed %d drain: %v\n%s", seed, err, s.dump())
		}
	}
}

const merged Standing = NotStarted + 1

type sim struct {
	r         *rand.Rand
	g         *Graph
	waits     []Edge // the waits the run has, in the order they came
	keys      []string
	at        map[string]Standing
	uses      map[string][]string // the surfaces each ticket uses
	blockers  map[string][]string // the tracker's blockers, a graph with no cycle
	contracts map[[2]string]bool  // pairs where one uses a contract the other writes
	holder    map[string]string   // each surface's lease holder
	last      string
}

func newSim(seed uint64) *sim {
	r := rand.New(rand.NewPCG(seed, seed*7919+1))
	s := &sim{r: r, g: New(), at: map[string]Standing{}, uses: map[string][]string{},
		blockers: map[string][]string{}, contracts: map[[2]string]bool{}, holder: map[string]string{}}
	n, surfaces := 3+r.IntN(10), 1+r.IntN(5)
	for i := range n {
		k := fmt.Sprintf("T-%d", i)
		s.keys = append(s.keys, k)
		s.at[k] = NotStarted
		for sf := range surfaces {
			if r.IntN(3) == 0 {
				s.uses[k] = append(s.uses[k], fmt.Sprintf("s%d", sf))
			}
		}
		for j := range i {
			if r.IntN(6) == 0 {
				s.blockers[k] = append(s.blockers[k], s.keys[j])
			}
			if r.IntN(4) == 0 {
				s.contracts[[2]string{k, s.keys[j]}] = true
				s.contracts[[2]string{s.keys[j], k}] = true
			}
		}
	}
	return s
}

func (s *sim) standing(k string) Standing { return s.at[k] }

// wait gives the run e, unless it has it, and builds the graph again.
func (s *sim) wait(e Edge) {
	if s.at[e.To] == merged || s.at[e.From] == merged || slices.ContainsFunc(s.waits, e.same) {
		return
	}
	s.waits = append(s.waits, e)
	s.rebuild()
}

// rebuild builds the graph from the run's waits through Wait, as each
// poll of the scheduler does; each wait afm ends leaves the run.
func (s *sim) rebuild() {
	s.g = New()
	p := Policy{Standing: s.standing}
	for _, e := range slices.Clone(s.waits) {
		if !slices.ContainsFunc(s.waits, e.same) {
			continue
		}
		_, broken := s.g.Wait(e, p)
		for _, b := range broken {
			if b.OK {
				s.waits = slices.DeleteFunc(s.waits, b.Ended.same)
			}
		}
	}
}

// index is k's place in build order.
func (s *sim) index(k string) int { return slices.Index(s.keys, k) }

func (s *sim) unfinished() []string {
	return slices.DeleteFunc(slices.Clone(s.keys), func(k string) bool { return s.at[k] == merged })
}

func (s *sim) pick(keys []string) (string, bool) {
	if len(keys) == 0 {
		return "", false
	}
	return keys[s.r.IntN(len(keys))], true
}

// simSteps are what may happen to a run, one picked at random each step.
var simSteps = []struct {
	name string
	do   func(s *sim)
}{
	{"start", func(s *sim) {
		if k, ok := s.pick(s.inStanding(NotStarted)); ok {
			s.start(k)
		}
	}},
	{"hold", func(s *sim) {
		if a, b, ok := s.pair(s.unfinished()); ok {
			s.wait(Edge{From: a, To: b, Kind: Hold, Says: "waits for " + b + " to merge"})
		}
	}},
	// A pull request merges after another it shares a contract with, or
	// after one ahead of it in build order: the plan's merge order.
	{"line", func(s *sim) {
		if a, b, ok := s.pair(slices.Concat(s.inStanding(OpenPR), s.inStanding(Green))); ok {
			c := s.contracts[[2]string{a, b}]
			if c || s.index(b) < s.index(a) {
				s.wait(Edge{From: a, To: b, Kind: Line, Says: "waits behind " + b, Contract: c})
			}
		}
	}},
	{"advance", func(s *sim) {
		if k, ok := s.pick(s.g.Movable(s.unfinished())); ok && s.at[k] != NotStarted && s.at[k] != Green {
			s.at[k]--
		}
	}},
	{"merge", func(s *sim) {
		if k, ok := s.pick(s.g.Movable(s.inStanding(Green))); ok {
			s.merge(k)
		}
	}},
	{"restart", (*sim).restart},
	{"lease", func(s *sim) {
		if k, ok := s.pick(s.unfinished()); ok {
			s.takeLeases(k)
		}
	}},
}

func (s *sim) step() {
	st := simSteps[s.r.IntN(len(simSteps))]
	s.last = st.name
	st.do(s)
}

// pair is two different keys of keys picked at random.
func (s *sim) pair(keys []string) (string, string, bool) {
	a, ok1 := s.pick(keys)
	b, ok2 := s.pick(keys)
	return a, b, ok1 && ok2 && a != b
}

func (s *sim) inStanding(st Standing) []string {
	return slices.DeleteFunc(slices.Clone(s.keys), func(k string) bool { return s.at[k] != st })
}

// start: k waits on its unmerged blockers and the leases others hold; with
// none left in the graph, it starts.
func (s *sim) start(k string) {
	for _, b := range s.blockers[k] {
		if s.at[b] != merged {
			s.wait(Edge{From: k, To: b, Kind: Blocker, Says: "waits for its blocker " + b})
		}
	}
	s.takeLeases(k)
	if len(s.g.Movable([]string{k})) == 1 {
		s.at[k] = Started
	}
}

// takeLeases takes each surface k uses that is free, and waits on the
// holder of each that is not.
func (s *sim) takeLeases(k string) {
	for _, sf := range s.uses[k] {
		h, held := s.holder[sf]
		switch {
		case !held:
			s.holder[sf] = k
		case h != k:
			s.wait(Edge{From: k, To: h, Kind: Lease, Says: "waits for " + h + "'s lease on " + sf})
		}
	}
}

func (s *sim) merge(k string) {
	s.at[k] = merged
	s.waits = slices.DeleteFunc(s.waits, func(e Edge) bool { return e.From == k || e.To == k })
	for sf, h := range s.holder {
		if h == k {
			delete(s.holder, sf)
		}
	}
	s.rebuild()
}

// restart drops every lease and lease wait, then the unfinished tickets
// take their leases again in a random order.
func (s *sim) restart() {
	s.waits = slices.DeleteFunc(s.waits, func(e Edge) bool { return e.Kind == Lease })
	s.holder = map[string]string{}
	s.rebuild()
	order := s.unfinished()
	s.r.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	for _, k := range order {
		if s.at[k] != NotStarted || s.r.IntN(2) == 0 {
			s.takeLeases(k)
		}
	}
}

func (s *sim) check() error {
	if c := s.g.Cycle(); c != nil {
		return fmt.Errorf("cycle: %s", PathText(c))
	}
	for _, e := range s.g.Edges() {
		if s.at[e.From] == merged || s.at[e.To] == merged {
			return fmt.Errorf("a wait on a merged ticket: %s", e)
		}
	}
	if open := s.unfinished(); len(open) > 0 && len(s.g.Movable(open)) == 0 {
		return fmt.Errorf("every unfinished ticket waits: %v", open)
	}
	return nil
}

// drain lets the tickets that can move go until all merged; waits are
// only ended, not added, so it must finish.
func (s *sim) drain() error {
	for range 10 * len(s.keys) * 4 {
		open := s.unfinished()
		if len(open) == 0 {
			return nil
		}
		free := s.g.Movable(open)
		if len(free) == 0 {
			return fmt.Errorf("every unfinished ticket waits: %v", open)
		}
		k := free[0]
		if s.at[k] == Green {
			s.merge(k)
			continue
		}
		s.at[k]--
	}
	return fmt.Errorf("not all merged: %v", s.unfinished())
}

func (s *sim) dump() string {
	out := ""
	for _, k := range s.keys {
		out += fmt.Sprintf("%s standing %d uses %v blockers %v\n", k, s.at[k], s.uses[k], s.blockers[k])
		if why, stuck := s.g.Stuck(k); stuck {
			out += fmt.Sprintf("  held for a person: %s\n", why)
		}
	}
	for _, e := range s.g.Edges() {
		out += e.String() + "\n"
	}
	return out
}
