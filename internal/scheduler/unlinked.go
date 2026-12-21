package scheduler

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// The plan reads a ticket's tracker links once, when it is planned or
// joins, so a link deleted since would hold the ticket's start and merge
// for good. Each listing
// drops from the plan a tracker blocker whose link is gone, and saves the
// plan, so the merge line and afm merge, which read the saved plan, stop
// waiting on it too.

// blockerUnlinker saves a run's plan with a blocker dropped. *store.Store
// is one; without it the run drops it from its own plan alone.
type blockerUnlinker interface {
	BlockerUnlinked(ctx context.Context, runID int64, body, ticket, blocker string) error
}

// dropUnlinked drops each planned ticket's tracker blocker whose link the
// last listing no longer showed. A ticket the listing did not read for
// links keeps its plan's blockers.
func (s *Scheduler) dropUnlinked(ctx context.Context, l *loop) {
	p := s.planNow()
	if p == nil || len(l.linked) == 0 {
		return
	}
	for _, key := range p.Keys() {
		links, read := l.linked[key]
		if !read {
			continue
		}
		for _, b := range p.TrackerBlockers(key) {
			if !slices.Contains(links, b) {
				p = s.dropBlocker(ctx, p, key, b)
			}
		}
	}
}

// dropBlocker takes into the run's plan, and its saved plan, key no longer
// waiting for blocker, and returns the plan it took.
func (s *Scheduler) dropBlocker(ctx context.Context, p Plan, key, blocker string) Plan {
	dropped, ok := p.WithoutBlocker(key, blocker)
	if !ok {
		return p
	}
	s.setPlan(dropped, "", "")
	s.saveUnlinked(ctx, dropped, key, blocker)
	s.log.Info("a planned blocker's tracker link was removed; the ticket no longer waits for it", "ticket", key, "blocker", blocker)
	return dropped
}

// saveUnlinked saves the plan with blocker dropped from key, when the store
// can; a failure is logged, and the run still goes on without the wait.
func (s *Scheduler) saveUnlinked(ctx context.Context, p plan.Plan, key, blocker string) {
	u, ok := s.d.Store.(blockerUnlinker)
	if !ok {
		return
	}
	body, err := json.Marshal(p)
	if err == nil {
		err = u.BlockerUnlinked(ctx, s.cfg.RunID, string(body), key, blocker)
	}
	if err != nil {
		s.log.Warn("save the plan with a removed tracker link dropped", "ticket", key, "blocker", blocker, "err", err)
	}
}
