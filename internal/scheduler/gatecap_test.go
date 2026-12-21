package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
)

// A gate stopped at its time cap holds the ticket for the operator with one
// item saying so and what the gate was running, not a fix round.
func TestGatePastItsCapHoldsTheTicketWithOneItem(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	why := "it ran past its time cap of 45m0s and afm stopped it; it was running /team:review on commit abc1234 in round 0"
	r.gate.outcomes["DEV-1"] = review.Outcome{Incomplete: why}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertStalled(t, r, why, 0, false)
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventStalled)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || stallKind(evs) != HoldReview || !strings.Contains(evs[0].Body, "time cap") {
		t.Errorf("stalls = %+v, want one review hold about the time cap", evs)
	}
}
