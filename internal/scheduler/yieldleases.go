package scheduler

import (
	"context"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventLeasesYielded is written when a ticket not building gives up its
// leases so another may build; its subject is the ticket and its
// body why.
const EventLeasesYielded = "leases_yielded"

// A ticket that is not building holds no surface another could build on.
// Otherwise a run can end with one ticket held waiting for another to merge
// while keeping the surface it held across a restart, and that other, whose
// open pull request needed only a fix round, held behind it for the surface.

// yieldLeases releases the leases of key, which is not building, and
// forgets those it kept across a restart, saying why once per release. It
// takes them again when it starts (grantProduced).
func (s *Scheduler) yieldLeases(ctx context.Context, l *loop, key, why string) {
	delete(l.kept, key)
	if s.d.Surfaces == nil {
		return
	}
	n, err := s.d.Surfaces.ReleaseTicketLeases(ctx, s.cfg.RunID, key, why)
	if err != nil {
		s.log.Warn("release the leases of a ticket not building", "ticket", key, "err", err)
		return
	}
	if n == 0 {
		return
	}
	s.log.Info("gave up its leases", "ticket", key, "reason", why)
	s.appendEvent(ctx, store.Event{Kind: EventLeasesYielded, Subject: key, Body: why})
}

// openPR reports whether key, about to build, has a pull request open: a
// fix round to it is nearest to merging.
func (l *loop) openPR(key string) bool {
	c, ok := l.continuing[key]
	return ok && c.pr != 0
}

// nearMerge reports whether key has a pull request open: waiting on it,
// or about to build a fix round to it.
func (l *loop) nearMerge(key string) bool {
	_, open := l.waiting[key]
	return open || l.openPR(key)
}

// unwindAtEnd runs as the run would end with nothing building: it breaks
// the cycles of waits left and lists again, and reports whether a ticket
// started, so a run never ends with every ticket held when one could go on
// that ends now never reaches.
func (s *Scheduler) unwindAtEnd(ctx context.Context, l *loop) bool {
	if l.stopErr != nil {
		return false
	}
	before := len(l.inflight)
	s.unwindWaits(ctx, l)
	s.list(ctx, l)
	return len(l.inflight) > before
}

// yieldsTo reports whether holder, holding kept leases and not started,
// gives way to key for a surface they share: key has a pull request open
// and holder has none, so key's fix round never waits behind it.
func (l *loop) yieldsTo(holder, key string) bool {
	return l.openPR(key) && !l.openPR(holder)
}

// yieldKeptTo releases the kept leases of every ticket that gives way to
// key (yieldsTo) on a surface they share, as key starts.
func (s *Scheduler) yieldKeptTo(ctx context.Context, l *loop, key string) {
	p := s.planNow()
	if p == nil {
		return
	}
	for _, holder := range slices.Sorted(maps.Keys(l.kept)) {
		if l.seen[holder] || !l.yieldsTo(holder, key) {
			continue
		}
		if surface, ok := p.Shared(key, holder); ok {
			s.yieldLeases(ctx, l, holder, "gave up "+surface+" to "+key+": its pull request is open and this ticket has none")
		}
	}
}
