package scheduler

import (
	"context"
	"encoding/json"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// applyContractReleases takes into the run's plan each contract wait an
// operator released since it last looked. One that cannot be
// read or applied is logged and skipped: the wait stays as the plan had it.
func (s *Scheduler) applyContractReleases(ctx context.Context, l *loop) {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, store.EventContractWaitReleased)
	if err != nil {
		s.log.Warn("read the contract waits operators released", "err", err)
		return
	}
	for _, e := range evs {
		if e.ID <= l.releasesSeen {
			continue
		}
		l.releasesSeen = e.ID
		p := s.planNow()
		if p == nil {
			continue
		}
		var r plan.ContractRelease
		if err := json.Unmarshal([]byte(e.Body), &r); err != nil {
			s.log.Warn("read a contract wait release", "pair", e.Subject, "err", err)
			continue
		}
		released, err := p.WithContractRelease(r)
		if err != nil {
			s.log.Warn("apply a contract wait release", "pair", e.Subject, "err", err)
			continue
		}
		s.setPlan(released, "", "")
		s.log.Info("contract wait released by the operator", "ticket", r.Ticket, "writer", r.Writer, "by", r.By, "why", r.Why)
	}
}
