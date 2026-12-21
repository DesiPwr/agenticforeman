package scheduler

import (
	"context"
	"testing"
)

// repairedEvents counts the repair events recorded for decision id.
func repairedEvents(t *testing.T, s *Scheduler, id int64) int {
	t.Helper()
	evs, err := s.d.Decisions.DecisionEvents(context.Background(), EventRequestRepaired, id)
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

// afm once logged ticket_request_repaired for requests with no
// question ticket, though nothing was done to them: a request with
// nothing to repair records no repair.
func TestARequestWithNothingToRepairRecordsNoRepair(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	s := start()
	s.repairRequests(ctx)
	if n := repairedEvents(t, s, d.ID); n != 0 {
		t.Errorf("repair events for a request with no question ticket = %d, want none", n)
	}
}

// A request whose question ticket is still open is repaired, once: the
// question relates to its ticket, and the repair is recorded.
func TestARequestWithAnOpenQuestionIsRepairedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	s := start()
	s.syncDecisions(ctx)
	if got, _ := r.store.PersonDecisionByID(ctx, d.ID); got.TrackerKey == "" {
		t.Fatal("the request's question was not filed")
	}
	s.repairRequests(ctx)
	s.repairRequests(ctx)
	if n := repairedEvents(t, s, d.ID); n != 1 {
		t.Errorf("repair events = %d, want one", n)
	}
}
