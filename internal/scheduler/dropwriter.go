package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// releaseWriter says, once for each consumer, that a contract key was to
// write no longer holds it: key was dropped and will never write it, so
// each consumer keeps the contract's frozen version, or the base branch
// when none froze, as its base. The waits themselves end in
// waitFor and unmergedOf, which skip a dropped ticket.
func (s *Scheduler) releaseWriter(ctx context.Context, l *loop, key string) {
	if s.d.Surfaces == nil {
		return
	}
	surfaces, err := s.d.Surfaces.ListSurfaces(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the surfaces a dropped ticket was to write", "ticket", key, "err", err)
		return
	}
	for _, sf := range surfaces {
		ref := store.SurfaceRef(sf.Repo, sf.Name)
		producers, err := s.d.Surfaces.ProducersOf(ctx, s.cfg.RunID, ref)
		if err != nil || !slices.Contains(producers, key) {
			continue
		}
		consumers, err := s.d.Surfaces.ConsumersOf(ctx, s.cfg.RunID, ref)
		if err != nil {
			s.log.Warn("read the consumers of a contract a dropped ticket was to write", "ticket", key, "surface", sf.Name, "err", err)
			continue
		}
		base := s.contractBase(ctx, ref, sf.Name)
		for _, c := range consumers {
			if c == key || l.merged[c] || l.closed[c] || l.dropped[c] {
				continue
			}
			s.log.Info("no longer waits on a dropped ticket for a contract it was to write",
				"ticket", c, "dropped", key, "surface", sf.Name, "base", base)
		}
	}
}

// contractBase is what a consumer of surface builds against now its writer
// was dropped: the frozen version, or the base branch when none froze.
func (s *Scheduler) contractBase(ctx context.Context, ref, name string) string {
	cv, err := s.d.Surfaces.FrozenContract(ctx, s.cfg.RunID, ref)
	switch {
	case err == nil:
		return fmt.Sprintf("keeps %s v%d, the frozen version, as its base", name, cv.Version)
	case errors.Is(err, store.ErrNotFound):
		return "no frozen version: it builds against the base branch as it is"
	}
	s.log.Warn("read the frozen contract a dropped ticket was to write", "surface", name, "err", err)
	return "its frozen version could not be read"
}

// droppedTickets are the run's tickets dropped from it, read from the store
// for a build's brief, which runs away from the loop.
func (s *Scheduler) droppedTickets(ctx context.Context) (map[string]bool, error) {
	ts, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("read the run's dropped tickets: %w", err)
	}
	out := map[string]bool{}
	for _, t := range ts {
		if t.State == StateDropped {
			out[t.Key] = true
		}
	}
	return out, nil
}

// liveWriters are producers less those dropped from the run. gone says
// every one was dropped: nobody is left to write the surface, so nothing
// waits on it.
func liveWriters(l *loop, producers []string) (live []string, gone bool) {
	live = slices.DeleteFunc(slices.Clone(producers), func(p string) bool { return l.dropped[p] })
	return live, len(producers) > 0 && len(live) == 0
}
