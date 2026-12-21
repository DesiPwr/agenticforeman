package plan

import (
	"fmt"
	"slices"
	"strings"
)

// Parallelism is how much of a plan can build at once, shown before it is
// approved: its tickets, the longest chain of holds and blockers
// (each ticket in it waits for the one before: a blocker, a contract, or a
// conflict set it shares), and the expected peak of builders running when
// every ticket takes as long as any other. Builders is the cap the peak
// was worked out under, 0 for none.
type Parallelism struct {
	Tickets  int      `json:"tickets"`
	Chain    []string `json:"chain"`
	Peak     int      `json:"peak"`
	Builders int      `json:"builders,omitempty"`
}

// Parallelism works out the plan's parallelism with at most builders
// running at once, 0 for no cap.
func (p Plan) Parallelism(builders int) Parallelism {
	after := p.holdEdges()
	return Parallelism{Tickets: len(p.Order), Chain: p.longestChain(after), Peak: p.peak(after, builders), Builders: builders}
}

// holdEdges are, for each planned ticket, the tickets it starts after: its
// planned blockers, the writers of contracts it uses, and the members of
// its conflict sets ahead of it in build order.
func (p Plan) holdEdges() map[string][]string {
	out := map[string][]string{}
	for _, key := range p.Order {
		for _, o := range p.Order {
			if o != key && (slices.Contains(p.WaitsFor(key), o) || p.ContractOf(key, o) != "" ||
				(p.Rank(o) < p.Rank(key) && p.Conflicts(key, o))) {
				out[key] = append(out[key], o)
			}
		}
	}
	return out
}

// longestChain is the longest path of holds, first ticket first. A loop
// of contract waits, which afm breaks when the run starts, is cut where it
// closes.
func (p Plan) longestChain(after map[string][]string) []string {
	memo := map[string][]string{}
	onPath := map[string]bool{}
	var chain func(string) []string
	chain = func(key string) []string {
		if c, ok := memo[key]; ok {
			return c
		}
		onPath[key] = true
		var best []string
		for _, o := range after[key] {
			if onPath[o] {
				continue
			}
			if c := chain(o); len(c) > len(best) {
				best = c
			}
		}
		onPath[key] = false
		memo[key] = append(slices.Clone(best), key)
		return memo[key]
	}
	var longest []string
	for _, key := range p.Order {
		if c := chain(key); len(c) > len(longest) {
			longest = c
		}
	}
	return longest
}

// peak runs the plan in steps of one ticket's build each, starting every
// ticket whose holds have all finished, in build order, up to builders,
// and is the most that ran in one step. A step where nothing can start
// while nothing runs is a loop of holds: its first ticket starts, as the
// scheduler breaks such a wait.
func (p Plan) peak(after map[string][]string, builders int) int {
	done := map[string]bool{}
	most := 0
	for len(done) < len(p.Order) {
		now := p.step(after, done, builders)
		if len(now) == 0 {
			i := slices.IndexFunc(p.Order, func(k string) bool { return !done[k] })
			now = []string{p.Order[i]}
		}
		for _, key := range now {
			done[key] = true
		}
		most = max(most, len(now))
	}
	return most
}

// step is the tickets that start in one step, in build order: each not
// done whose holds are all done and that shares no conflict set with one
// starting before it, up to builders.
func (p Plan) step(after map[string][]string, done map[string]bool, builders int) []string {
	var now []string
	for _, key := range p.Order {
		if done[key] || (builders > 0 && len(now) >= builders) {
			continue
		}
		waits := slices.ContainsFunc(after[key], func(o string) bool { return !done[o] })
		if !waits && !slices.ContainsFunc(now, func(o string) bool { return p.Conflicts(key, o) }) {
			now = append(now, key)
		}
	}
	return now
}

// ParallelismText is the plan's parallelism as afm plan --show prints it.
func ParallelismText(par Parallelism) string {
	if par.Tickets == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nParallelism: %d tickets; longest chain of holds and blockers: %d", par.Tickets, len(par.Chain))
	if len(par.Chain) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(par.Chain, ", "))
	}
	fmt.Fprintf(&b, "; expected peak of builders running: %d", par.Peak)
	if par.Builders > 0 {
		fmt.Fprintf(&b, " of %d", par.Builders)
	}
	b.WriteString("\n")
	return b.String()
}
