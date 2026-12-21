package scheduler

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket another ticket of the run is held for goes first among those
// that cannot build at once. Otherwise a ticket nobody waits on can take
// the conflict set another shares with it while a third waits for that
// other to merge, so two tickets wait on one not running.

// startPass is what one startReady pass carries from ticket to ticket.
type startPass struct {
	waited   map[string]bool        // tickets others wait on (waitedOn)
	first    []string               // of those, the ones that could not start at this pass
	open     []store.PersonDecision // decisions that hold tickets (holdingDecisions)
	readable bool                   // whether the holding decisions could be read
	noRoom   bool                   // the conductor's capacity checks failed at this pass
}

// keepFirst adds key to first when others wait on it, so a later ticket
// sharing a conflict set with it waits for it.
func (ps *startPass) keepFirst(key string) {
	if ps.waited[key] {
		ps.first = append(ps.first, key)
	}
}

// mayStart reports whether nothing but a builder and room keeps key from
// starting at this pass. mergesFirst comes before the conflict set, so a
// ticket shows the merge it waits for, and before contractsFrozen, which
// clears a merge wait it does not see.
func (s *Scheduler) mayStart(ctx context.Context, l *loop, ps *startPass, key string) bool {
	// After a stop (the weekly cap, at the conductor's capacity check
	// earlier in the pass) nothing more starts anywhere, a worker included.
	if l.stopErr != nil || l.seen[key] || l.joining[key] || !ps.readable || s.planHeld(ctx, l, key) || s.decisionHeld(ctx, l, ps.open, key) || s.fixFirst(ctx, l, key) ||
		!s.mergesFirst(ctx, l, key) {
		return false
	}
	if s.queuedBehind(ctx, l, key) || s.behindWaitedOn(ctx, l, key, ps.first) {
		ps.keepFirst(key)
		return false
	}
	return s.contractsFrozen(ctx, l, key) && !s.waitsForItsBuilder(ctx, l, key)
}

// waitedOn are the tickets another ticket of the run, not merged or
// closed, is held for: waiting for its merge (heldFor) or blocked by it in
// the tracker.
func (s *Scheduler) waitedOn(l *loop) map[string]bool {
	var keys []string
	if p := s.planNow(); p != nil {
		keys = p.Keys()
	}
	keys = append(keys, slices.Sorted(maps.Keys(l.blockers))...)
	out := map[string]bool{}
	for _, key := range keys {
		if l.merged[key] || l.closed[key] {
			continue
		}
		for _, k := range slices.Concat(s.heldFor(l, key), l.blockers[key]) {
			if k != key {
				out[k] = true
			}
		}
	}
	return out
}

// inPlanOrder sorts ready tickets with those others wait on first, then by
// the plan's build order. Tickets the plan does not rank keep the tracker's
// order, after the ranked ones.
func (s *Scheduler) inPlanOrder(ready []tracker.Ticket, waited map[string]bool) []tracker.Ticket {
	p := s.planNow()
	if p == nil {
		return ready
	}
	sorted := slices.Clone(ready)
	slices.SortStableFunc(sorted, func(a, b tracker.Ticket) int {
		return cmp.Or(cmp.Compare(boolRank(!waited[a.Key]), boolRank(!waited[b.Key])), cmp.Compare(p.Rank(a.Key), p.Rank(b.Key)))
	})
	return sorted
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// behindWaitedOn reports whether key must wait for a ticket others wait on
// that could not start at this listing, as first lists them, because the
// two share a conflict set: key starting would take the set from it.
// It records key queued naming that ticket and the set's surface.
func (s *Scheduler) behindWaitedOn(ctx context.Context, l *loop, key string, first []string) bool {
	p := s.planNow()
	if p == nil {
		return false
	}
	for _, other := range first {
		if l.cycleWins[key][other] {
			continue
		}
		if surface, ok := p.Shared(key, other); ok {
			// A wait like any conflict set's, so a cycle through it is
			// broken as theirs are (notStartedWaits, breakCycle).
			l.firstWaits[key] = waitEdge{from: key, to: other, kind: waitSet, surface: surface}
			delete(l.awaiting, key)
			s.markQueued(ctx, l, key, ConflictWaitText(other, surface))
			return true
		}
	}
	return false
}
