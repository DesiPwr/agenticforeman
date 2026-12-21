package scheduler

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// keepLeases gives a ticket that was building when the run stopped the
// leases the stop released, so it is resumed before, and never queued
// behind, a ticket that wants the same surface: every release
// restarts afm, and a ticket that lost its surface lost up to an hour.
func (s *Scheduler) keepLeases(ctx context.Context, l *loop, key string) {
	if s.d.Surfaces == nil {
		return
	}
	kept, err := s.d.Surfaces.KeepStoppedLeases(ctx, s.cfg.RunID, key)
	if err != nil {
		s.log.Warn("keep the leases a ticket held when afm stopped", "ticket", key, "err", err)
		return
	}
	for _, k := range kept {
		l.kept[key] = append(l.kept[key], k.Surface)
		// Worded as the event is, so the log and the event log say the same.
		s.log.Info("kept "+k.Surface+" across the restart", "ticket", key, "surface", k.Surface)
	}
}

// stopLeases releases a ticket's leases as a stop's, which the run gives
// back when it continues (keepLeases).
func (s *Scheduler) stopLeases(ctx context.Context, key string) {
	if s.d.Surfaces == nil {
		return
	}
	if _, err := s.d.Surfaces.ReleaseTicketLeases(ctx, s.cfg.RunID, key, store.LeaseStoppedReason); err != nil {
		s.log.Warn("release leases", "ticket", key, "err", err)
	}
}

// keptHolders are the tickets holding kept leases that have not started
// again, which a ticket sharing their surface waits for as for one building.
func (l *loop) keptHolders() []string {
	var out []string
	for key := range l.kept {
		if !l.seen[key] {
			out = append(out, key)
		}
	}
	return out
}

// keptFirst puts the tickets with a pull request open, then those holding
// kept leases, ahead of the others, keeping each group's order, so they
// take a free builder first: a fix round to an open pull request is nearest
// to merging.
func (l *loop) keptFirst(ready []tracker.Ticket) []tracker.Ticket {
	if len(l.kept) == 0 && len(l.continuing) == 0 {
		return ready
	}
	sorted := slices.Clone(ready)
	slices.SortStableFunc(sorted, func(a, b tracker.Ticket) int {
		return cmp.Compare(l.rankKept(b.Key), l.rankKept(a.Key))
	})
	return sorted
}

func (l *loop) rankKept(key string) int {
	if l.openPR(key) {
		return 2
	}
	if _, kept := l.kept[key]; kept {
		return 1
	}
	return 0
}

// settleKept forgets the kept leases of tickets that started, whose build
// holds them now, and releases those of tickets that will not start in this
// start of the run, held or otherwise seen, so they block nobody.
func (s *Scheduler) settleKept(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.kept)) {
		if !l.seen[key] {
			continue
		}
		if !l.inflight[key] {
			s.endLeases(ctx, key)
		}
		delete(l.kept, key)
	}
}

// stopKept releases, as a stop's, the kept leases of tickets that did not
// start before the run ended, so a later continue gives them back again.
func (s *Scheduler) stopKept(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.kept)) {
		s.stopLeases(context.WithoutCancel(ctx), key)
		delete(l.kept, key)
	}
}
