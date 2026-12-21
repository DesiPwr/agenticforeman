package scheduler

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// AppliesDecision reports whether run runID applies the answer to d: the
// run that raised it, while that run runs; once it has ended, a run that
// holds one of its tickets (holds). Another running run in the repo never
// takes it: such a run once applied another run's decision and ended
// counting that run's ticket among its own.
func AppliesDecision(d store.PersonDecision, runID int64, raiserRunning bool, holds func(key string) bool) bool {
	if d.RunID == runID {
		return true
	}
	if raiserRunning {
		return false
	}
	return slices.ContainsFunc(d.Tickets, holds)
}

// unappliedDecisions are the answered decisions of the repo not yet
// applied that this run applies, oldest first.
func (s *Scheduler) unappliedDecisions(ctx context.Context) ([]store.PersonDecision, error) {
	ds, err := s.d.Decisions.RepoUnappliedPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("list answered decisions: %w", err)
	}
	return slices.DeleteFunc(ds, func(d store.PersonDecision) bool { return !s.appliesDecision(ctx, d) }), nil
}

// appliesDecision is AppliesDecision for this run. A raising run that
// cannot be read is taken to be running, so no other run takes its
// decision by mistake; the next poll reads it again.
func (s *Scheduler) appliesDecision(ctx context.Context, d store.PersonDecision) bool {
	if d.RunID == s.cfg.RunID {
		return true
	}
	raiser, err := s.d.Store.GetRun(ctx, d.RunID)
	if err != nil {
		s.log.Warn("read the run that raised a decision; this run leaves it", "decision", d.ID, "run", d.RunID, "err", err)
		return false
	}
	return AppliesDecision(d, s.cfg.RunID, raiser.State == store.RunRunning, func(key string) bool { return s.holdsTicket(ctx, key) })
}

// holdsTicket reports whether key is this run's own ticket: in its plan,
// or, for a run without one, among the tickets it recorded.
func (s *Scheduler) holdsTicket(ctx context.Context, key string) bool {
	if p := s.planNow(); p != nil {
		return p.Planned(key)
	}
	_, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	return err == nil
}
