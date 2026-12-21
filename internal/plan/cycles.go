package plan

import (
	"fmt"
	"slices"
	"strings"
)

// ContractOf is a surface key consumes whose contract other produces, as
// the plan graph names it; "" when none, when either is not planned, or
// when an operator released key's wait on other.
func (p Plan) ContractOf(key, other string) string {
	if p.ContractReleased(key, other) {
		return ""
	}
	return p.usesContractOf(key, other)
}

// maxContractCycles bounds the loops ContractCycles lists, and
// maxLoopSteps the paths it follows looking for them, so a plan dense
// with contracts cannot make it search without end.
const (
	maxContractCycles = 50
	maxLoopSteps      = 100000
)

// ContractCycles are the loops of planned tickets each using a contract
// the next writes, as a person reads them: a pair that writes contracts
// for each other, or a longer loop. Each starts at the ticket earliest in
// build order and says that afm starts it first: the scheduler's wait
// graph ends its wait for a contract, so it writes its own and the others
// wait for that. Splitting one of them before building avoids
// the wait, and in the merge line only one green on the current base can
// go first.
func (p Plan) ContractCycles() []string {
	var out []string
	for _, loop := range p.contractLoops() {
		out = append(out, p.loopText(loop))
	}
	return out
}

// contractLoops are the plan's loops of contract waits, each once, each
// starting at its ticket earliest in build order, in build order.
func (p Plan) contractLoops() [][]string {
	uses := map[string][]string{}
	for _, a := range p.Order {
		for _, b := range p.Order {
			if p.ContractOf(a, b) != "" {
				uses[a] = append(uses[a], b)
			}
		}
	}
	f := loopFinder{p: p, uses: uses}
	for _, start := range p.Order {
		f.walk(start, []string{start})
	}
	return f.loops
}

// loopFinder walks the plan's contract waits for loops.
type loopFinder struct {
	p     Plan
	uses  map[string][]string
	loops [][]string
	steps int
}

// walk follows path's waits to tickets later in build order than start,
// recording each path that comes back to start as a loop.
func (f *loopFinder) walk(start string, path []string) {
	for _, next := range f.uses[path[len(path)-1]] {
		if f.steps++; len(f.loops) >= maxContractCycles || f.steps > maxLoopSteps {
			return
		}
		switch {
		case next == start:
			f.loops = append(f.loops, slices.Clone(path))
		case f.p.Rank(next) > f.p.Rank(start) && !slices.Contains(path, next):
			f.walk(start, append(path, next))
		}
	}
}

// loopText is a loop of contract waits as afm plan --show and the plan
// page list it.
func (p Plan) loopText(loop []string) string {
	first := loop[0]
	tail := fmt.Sprintf("; afm starts %s first, as it is earliest in build order: it writes its own contract, which the others wait for", first)
	if len(loop) == 2 {
		a, b := loop[0], loop[1]
		return fmt.Sprintf("%s and %s write contracts for each other: %s uses %s, which %s writes, and %s uses %s, which %s writes",
			a, b, a, p.ContractOf(a, b), b, b, p.ContractOf(b, a), a) + tail
	}
	uses := make([]string, len(loop))
	for i, k := range loop {
		next := loop[(i+1)%len(loop)]
		uses[i] = fmt.Sprintf("%s uses %s, which %s writes", k, p.ContractOf(k, next), next)
	}
	uses[len(uses)-1] = "and " + uses[len(uses)-1]
	names := strings.Join(loop[:len(loop)-1], ", ") + " and " + loop[len(loop)-1]
	return names + " write contracts in a loop: " + strings.Join(uses, "; ") + tail
}
