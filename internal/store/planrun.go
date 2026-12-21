package store

import (
	"context"
	"fmt"
)

// planRoot is the SQL for the run whose plan the run aliased r builds: its
// plan_run, or its own id when it was planned afresh.
func planRoot(r string) string {
	return "CASE " + r + ".plan_run WHEN 0 THEN " + r + ".id ELSE " + r + ".plan_run END"
}

// SetRunPlanFrom records that runID builds again on run from's approved
// plan, as a person's resume does. It stores from's own plan, so a chain of
// resumes shares one plan and the ticket's one retry counts across all of
// them (TicketRetried). Either run missing is an error wrapping ErrNotFound.
func (s *Store) SetRunPlanFrom(ctx context.Context, runID, from int64) error {
	return execOne(ctx, s.db, fmt.Sprintf("record run %d as a rerun of run %d's plan", runID, from),
		`UPDATE runs SET plan_run = (SELECT `+planRoot("f")+` FROM runs f WHERE f.id = ?)
		 WHERE id = ? AND EXISTS (SELECT 1 FROM runs f WHERE f.id = ?)`, from, runID, from)
}
