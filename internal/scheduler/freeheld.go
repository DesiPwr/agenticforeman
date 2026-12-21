package scheduler

import (
	"context"
	"fmt"
	"strings"
)

// freeHeld runs as the run would end with nothing building, after
// unwindAtEnd started nothing: each ticket not started that the wait graph
// shows can move (no wait, not held for a person), but that the scheduler
// still holds for another ticket's merge or conflict set, goes on, and the
// run lists again. It reports whether a ticket started, so a run never
// ends with every ticket held while the graph shows one could go on.
func (s *Scheduler) freeHeld(ctx context.Context, l *loop) bool {
	if l.stopErr != nil || l.graph == nil {
		return false
	}
	freed := false
	for _, key := range s.notStarted(l) {
		if len(l.graph.Movable([]string{key})) == 1 && s.letGoOn(ctx, l, key) {
			freed = true
		}
	}
	if !freed {
		return false
	}
	before := len(l.inflight)
	s.list(ctx, l)
	return len(l.inflight) > before
}

// letGoOn lets key past every merge, conflict set and contract it is held for, and
// says so once; it reports whether key was held for any.
func (s *Scheduler) letGoOn(ctx context.Context, l *loop, key string) bool {
	on := s.heldFor(l, key)
	for _, k := range on {
		goesPast(l.holdWins, key, k)
	}
	if other, _, ok := s.startConflict(l, key); ok {
		goesPast(l.cycleWins, key, other)
		on = append(on, other)
	}
	for _, c := range l.contractWaits[key] {
		goesPast(l.contractWins, key, c.producer)
		on = append(on, c.producer+"'s "+c.surface+" contract")
	}
	if len(on) == 0 {
		return false
	}
	s.tellCycle(ctx, l, key, fmt.Sprintf("%s goes on: it was held for %s, but the wait graph shows it waits on no ticket", key, strings.Join(on, ", ")))
	return true
}

// goesPast records in wins that key goes on past other.
func goesPast(wins map[string]map[string]bool, key, other string) {
	if wins[key] == nil {
		wins[key] = map[string]bool{}
	}
	wins[key][other] = true
}
