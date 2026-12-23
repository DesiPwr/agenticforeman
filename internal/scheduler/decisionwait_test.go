package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// earlierDecision files, in an earlier run of the same repo, a decision
// holding DEV-1.
func earlierDecision(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	earlier, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: store.RunStopped})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: earlier.ID, Key: "DEV-1", State: StateHeld}); err != nil {
		t.Fatal(err)
	}
	d, err := decision.File(ctx, r.store, store.PersonDecision{RunID: earlier.ID, Asker: "architect",
		Question: "Keep the retry in DEV-1?", Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"},
		Options: []string{"Park it", "Keep it"}, Recommended: 1, Reason: "it hides the failure"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A park from a decision filed in an earlier run does
// not follow the ticket into a later run a person planned: the ticket is
// not parked, and the run's plan and tracker links decide its waits.
func TestAParkFromAnEarlierRunsDecisionDoesNotApplyInANewRun(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := earlierDecision(t, r)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Park: []string{"DEV-1"}, Reason: "out of this run"}})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	passes(t, r, 3)
	r.personMerges(t, "DEV-2")

	r.answerAndApply(t, d.ID)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if Parked(r.ticket(t, "DEV-1")) {
		t.Error("DEV-1 parked by an earlier run's decision")
	}
	if steps := r.applySteps(t, "DEV-1"); steps[StepParked].Decision != 0 || steps[StepResumed].Decision != d.ID {
		t.Errorf("DEV-1 steps = %+v, want it resumed, not parked, by decision %d", steps, d.ID)
	}
	// The person chose a park, so the timeline says why there is none.
	why := fmt.Sprintf("a park does not follow it into run %d", r.runID)
	if st := r.applySteps(t, "DEV-1")[StepNotParked]; st.Decision != d.ID || !strings.Contains(st.Detail, why) {
		t.Errorf("not parked step = %+v, want it saying %q", st, why)
	}
	wantNoNotes(t, r, "DEV-1")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Continuing a run whose ticket an
// earlier run's decision parked, left In Progress in the tracker, moves it
// back to ready and builds it on its branch, rather than keeping it out
// for a person.
func TestContinuingARunDropsAParkFromAnEarlierRunsDecision(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := earlierDecision(t, r)
	ctx := context.Background()
	// Answered and applied, as when it parked a ticket.
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := r.store.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateHeld,
		Waits: ParkedWaits(d.ID, r.runID, "DEV-1"), Branch: "afm/dev-1", PR: 100, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	waitFor(t, "DEV-1 built again", func() bool { return builderTook(r, "DEV-1") })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if Parked(r.ticket(t, "DEV-1")) {
		t.Errorf("DEV-1 = %+v, want the earlier run's park dropped", r.ticket(t, "DEV-1"))
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
