package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
)

// A ticket that builds on another needs that ticket's code on the base
// branch before it starts. A conflict set only keeps two tickets from
// building at once; this keeps one from starting until the other merges.

// reportedError is a builder's afm-report that was not "done".
type reportedError struct {
	status, summary string
}

func (e *reportedError) Error() string {
	return fmt.Sprintf("builder reported %s: %s", e.status, e.summary)
}

// mergesFirst reports whether every ticket key waits to see merged has
// merged, recording it as waiting for the rest when not. Those are the
// planned tickets it builds on or is blocked by, and those its builder
// reported needing.
func (s *Scheduler) mergesFirst(ctx context.Context, l *loop, key string) bool {
	open := s.unmergedOf(l, s.mergeWaits(l, key))
	if len(open) == 0 {
		// Cleared only if it was this wait: a consumer's wait for its
		// producers' merge is contractsFrozen's to clear.
		if l.depWaits[key] {
			delete(l.depWaits, key)
			s.setMergeWait(ctx, l, key, "")
		}
		return true
	}
	why := MergeWaitText(open)
	l.depWaits[key] = true
	s.setMergeWait(ctx, l, key, why)
	// Its leases, kept across a restart or left from a build, go, so no
	// ticket waits on one that waits for a merge.
	s.yieldLeases(ctx, l, key, "released while it is "+why+": a ticket held for a merge holds no surface")
	s.holdWaiting(ctx, l, key, slog.LevelInfo, why)
	return false
}

func (s *Scheduler) mergeWaits(l *loop, key string) []string {
	var keys []string
	if p := s.planNow(); p != nil {
		keys = p.WaitsFor(key)
	}
	keys = slices.Concat(keys, l.needs[key])
	slices.Sort(keys)
	// A merge afm let key go on without, to break a circular wait, it no
	// longer waits for, nor, as a split, for its source, which
	// waits for it.
	keys = l.notOwnSource(key, slices.Compact(keys))
	return slices.DeleteFunc(keys, func(k string) bool { return l.holdWins[key][k] })
}

// heldFor are the tickets not yet merged key is held until they merge, of
// every kind: those its plan and its builder say it waits for (mergeWaits)
// and the producers of a contract it uses that was never frozen
// (contractsFrozen). The wait graph and freeHeld read them.
func (s *Scheduler) heldFor(l *loop, key string) []string {
	keys := slices.Concat(s.mergeWaits(l, key), l.contractMerges[key])
	slices.Sort(keys)
	return s.unmergedOf(l, slices.Compact(keys))
}

// unmergedOf are the keys this run has seen and not seen merged. A planned
// ticket the tracker never listed as ready or blocked in this run is taken
// as finished before it: the tracker no longer has it waiting to be built.
// A dropped one will never merge, so nothing waits on it.
func (s *Scheduler) unmergedOf(l *loop, keys []string) []string {
	var out []string
	for _, k := range keys {
		_, listed := l.known[k]
		_, open := l.waiting[k]
		if !l.merged[k] && !l.dropped[k] && (listed || open || l.blocked[k] || l.inflight[k]) {
			out = append(out, k)
		}
	}
	return out
}

// reportedNeeds are the planned tickets, other than its own, that a
// builder's blocked report names: the code it says it needs. Plan is read
// through planNow, so a build's goroutine may ask.
func (s *Scheduler) reportedNeeds(key string, err error) []string {
	var rep *reportedError
	p := s.planNow()
	if p == nil || !errors.As(err, &rep) || rep.status != "blocked" {
		return nil
	}
	var out []string
	for _, k := range p.Keys() {
		if k != key && regexp.MustCompile(`\b`+regexp.QuoteMeta(k)+`\b`).MatchString(rep.summary) {
			out = append(out, k)
		}
	}
	return out
}

// waitOnNeeds puts a ticket whose builder reported needing another planned
// ticket's code back to waiting for that ticket to merge, rather than
// holding it, and reports whether it did. When every ticket it named has
// merged already, the report stalls the ticket as any other would. Its work
// stays in its worktree, which the next build merges the base into.
func (s *Scheduler) waitOnNeeds(ctx context.Context, l *loop, r *result) bool {
	if len(r.needs) == 0 {
		return false
	}
	open := s.unmergedOf(l, r.needs)
	if len(open) == 0 {
		r.stall = r.blocked.stall(ctx, r.err)
		return false
	}
	key := r.key
	if err := s.moveTo(context.WithoutCancel(ctx), key, s.cfg.Query.State); err != nil {
		r.stall = r.blocked.stall(ctx, fmt.Errorf("%w; moving it back to %s to wait: %w: %w", r.err, s.cfg.Query.State, ErrTracker, err))
		return false
	}
	l.needs[key] = append(l.needs[key], open...)
	delete(l.seen, key)
	names := strings.Join(open, ", ")
	// The comment goes first, so whoever sees the ticket waiting also finds
	// the tracker saying why.
	s.comment(ctx, key, fmt.Sprintf("afm put this ticket back to wait: its builder needs code from %s, which is in this plan and not merged yet. "+
		"It waits for %s to merge, then builds again on its kept worktree %s with the base merged in.", names, names, r.sb.Dir))
	s.mergesFirst(ctx, l, key)
	s.log.Info("waits for a merge its builder needs", "ticket", key, "needs", open)
	return true
}
