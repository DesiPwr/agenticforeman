package scheduler

import (
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// applyHold carries out the answer for key, a ticket the decision held: it
// waits for another ticket's merge, is parked out of the run, or resumes
// with the answer. One the answer orders after another ticket is never
// parked: it stays held with the wait recorded on it (see waitForMerge),
// and afm serve resumes it once that ticket merges, whichever run or person
// merges it. A park only holds in the run that filed the
// decision: in a later run a person planned, the run's plan and the
// tracker's links decide its waits, so it resumes. Otherwise a park from an
// earlier run would hold a ticket "until X merges" in a later plan.
func (s *Scheduler) applyHold(ctx context.Context, l *loop, a *applying, out plan.Applied, key string) {
	if i := slices.IndexFunc(out.Order, func(o plan.Order) bool { return o.Ticket == key }); i >= 0 {
		s.waitForMerge(ctx, l, a, key, out.Order[i].After)
		return
	}
	if !slices.Contains(out.Park, key) {
		s.resumeHeld(ctx, l, a, key, out.Reason)
		return
	}
	if a.d.RunID != s.cfg.RunID {
		s.applyStep(ctx, a, key, StepNotParked, fmt.Sprintf("The answer parks it, but decision %d was filed in run %d: "+
			"a park does not follow it into run %d, whose plan and tracker links decide its waits.", a.d.ID, a.d.RunID, s.cfg.RunID))
		s.log.Info("not parked: the decision was filed in an earlier run", "ticket", key, "decision", a.d.ID, "filed_in", a.d.RunID)
		s.resumeHeld(ctx, l, a, key, out.Reason)
		return
	}
	s.park(ctx, l, a, key, out.Reason)
}
