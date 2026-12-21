package scheduler

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventTicketState is recorded when a ticket is first listed queued and when
// a queued ticket starts, so a board following the run's events changes its
// row in place.
const EventTicketState = "ticket_state"

// Why a queued ticket waits, for the waits the scheduler names alone.
const (
	WaitBuilder  = "waits for a free builder"
	WaitCapacity = "waits for capacity"
	WaitTracker  = "waits to be ready in the tracker"
)

// markQueued records a ticket not yet started as queued with why it waits,
// once for each new reason.
func (s *Scheduler) markQueued(ctx context.Context, l *loop, key, why string) {
	l.marked[key] = true
	if why != WaitTracker && !strings.HasPrefix(why, WaitTrackerUnread) {
		// Listed ready, the run moves it on; only one the tracker never
		// lists is left to holdEndedContinued.
		l.touched(key)
	}
	if l.waits[key] == why {
		return
	}
	first := l.waits[key] == ""
	l.waits[key] = why
	s.save(ctx, store.Ticket{Key: key, State: StateQueued, Waits: why})
	if first {
		s.appendEvent(ctx, store.Event{Kind: EventTicketState, Subject: key, Body: StateQueued})
	}
}

// started records that a ticket listed queued, or stuck, left the queue to
// build.
func (s *Scheduler) started(ctx context.Context, l *loop, key string) {
	_, queued := l.waits[key]
	_, stuck := l.stuck[key]
	if !queued && !stuck {
		return
	}
	delete(l.waits, key)
	delete(l.stuck, key)
	s.appendEvent(ctx, store.Event{Kind: EventTicketState, Subject: key, Body: StateBuilding})
}

// listPlanned records every planned ticket not yet started, and not given a
// reason at this listing, as queued with why it waits: its blockers, the
// capacity that stopped the tickets before it, or the tracker not listing
// it as ready. So a run lists its whole plan from the start.
func (s *Scheduler) listPlanned(ctx context.Context, l *loop, set tracker.ReadySet, ready map[string]bool) {
	p := s.planNow()
	if p == nil {
		return
	}
	blockers := map[string][]string{}
	for _, b := range set.Blocked {
		blockers[b.Key] = b.By
	}
	for _, key := range p.Keys() {
		if l.seen[key] || l.inflight[key] || l.marked[key] || l.stuck[key] != "" {
			continue
		}
		if _, held := s.planHold(key); held {
			continue
		}
		switch by, blocked := blockers[key]; {
		case blocked:
			s.markQueued(ctx, l, key, s.blockerWaits(ctx, by))
		case ready[key]:
			s.markQueued(ctx, l, key, WaitCapacity)
		default:
			s.notReady(ctx, l, key)
		}
	}
}

// notReady records a planned ticket the tracker does not list ready: stuck
// when afm left it in progress with nothing building it, put back when a
// build this start launched moved it there (unstick), else waiting for the
// tracker. One waiting its turn in the queue keeps it (keepQueued).
func (s *Scheduler) notReady(ctx context.Context, l *loop, key string) {
	if queuedWait(l.waits[key]) {
		s.keepQueued(ctx, l, key)
		return
	}
	why, stuck := s.stuckWhy(ctx, l, key)
	switch {
	case !stuck:
		s.markQueued(ctx, l, key, WaitTracker)
	case !s.unstick(ctx, l, key):
		s.markStuck(ctx, l, key, why)
	}
}

// holdWaits holds every ticket still waiting when the run ends, keeping why:
// no later tick will check it again, so none is left queued as if it would
// still build. That covers what only this run could give (a contract, a
// merge, a surface, capacity) and what it was never going to see (a blocker
// not done, a ticket the tracker does not list as ready).
func (s *Scheduler) holdWaits(ctx context.Context, l *loop) {
	waiting := maps.Clone(l.waits)
	maps.Copy(waiting, l.awaiting)
	for _, key := range slices.Sorted(maps.Keys(waiting)) {
		if l.seen[key] || l.inflight[key] {
			continue
		}
		s.save(context.WithoutCancel(ctx), store.Ticket{Key: key, State: StateHeld, Waits: waiting[key]})
		s.appendEvent(context.WithoutCancel(ctx), store.Event{Kind: EventHeldWaiting, Subject: key, Body: waiting[key]})
	}
}
