package scheduler

import (
	"context"
	"encoding/json"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// beside lets key hold a produced surface beside a ticket the operator or
// the planner classed its overlap with additive there. A pair the
// rule classed is left to the store, as before.
func (s *Scheduler) beside(key string) store.Beside {
	return func(surface, holder string) bool {
		p := s.planNow()
		return p != nil && p.ReclassedAdditive(key, holder, surface)
	}
}

// applyOverlapClasses takes into the run's plan each overlap class and
// each contract wait release an operator recorded since it last looked.
// A class that cannot be read or applied is logged and skipped: the pair
// stays as the plan had it.
func (s *Scheduler) applyOverlapClasses(ctx context.Context, l *loop) {
	s.applyContractReleases(ctx, l)
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, store.EventOverlapClassed)
	if err != nil {
		s.log.Warn("read the overlap classes operators recorded", "err", err)
		return
	}
	for _, e := range evs {
		if e.ID <= l.overlapsSeen {
			continue
		}
		l.overlapsSeen = e.ID
		p := s.planNow()
		if p == nil {
			continue
		}
		var o plan.Overlap
		if err := json.Unmarshal([]byte(e.Body), &o); err != nil {
			s.log.Warn("read an overlap class", "pair", e.Subject, "err", err)
			continue
		}
		classed, err := p.WithOverlap(o)
		if err != nil {
			s.log.Warn("apply an overlap class", "pair", e.Subject, "err", err)
			continue
		}
		s.setPlan(classed, "", "")
		s.log.Info("overlap classed by the operator", "pair", e.Subject, "surface", o.Surface, "class", o.Class, "by", o.By, "why", o.Why)
	}
}
