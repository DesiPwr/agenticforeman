package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// An answer holding DEV-1
// until XY-9 merges links XY-9 as blocking it and keeps it held, never
// parked even by an architect that also says park, with the wait recorded
// on it: "waits for XY-9 to merge (decision N)". Nothing builds it until
// XY-9 merges; afm serve's sweep resumes it then.
func TestADecisionHoldingATicketUntilAnotherMergesRecordsTheWait(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	held := mergeWaitApplied(t, r, d, &fakeArchitect{apply: plan.Applied{Park: []string{"DEV-1"},
		Order: []plan.Order{{Ticket: "DEV-1", After: "XY-9"}}, Reason: "it needs XY-9 merged"}})

	if want := fmt.Sprintf("waits for XY-9 to merge (decision %d)", d.ID); held.State != StateHeld || held.Waits != want {
		t.Errorf("DEV-1 = %q waiting %q, want held waiting %q", held.State, held.Waits, want)
	}
	if got := r.tracker.linksMade(); !slices.Equal(got, []string{"XY-9 blocks DEV-1"}) {
		t.Errorf("links = %q, want XY-9 linked as blocking DEV-1", got)
	}
	steps := r.applySteps(t, "DEV-1")
	if steps[StepOrdered].Decision != d.ID || steps[StepWaitsMerge].Decision != d.ID ||
		steps[StepParked].Decision != 0 || steps[StepResumed].Decision != 0 {
		t.Errorf("DEV-1 steps = %+v, want it waiting by decision %d, not parked or resumed", steps, d.ID)
	}
	if builderTook(r, "DEV-1") || len(r.resumes()) != 0 {
		t.Error("DEV-1 was built before XY-9 merged")
	}
	if st := r.tracker.stateOf("DEV-1"); st != "In Progress" {
		t.Errorf("DEV-1 is %q in the tracker, want it left In Progress until XY-9 merges", st)
	}
	if c := r.tracker.commentsOn("DEV-1"); !slices.ContainsFunc(c, func(s string) bool { return strings.Contains(s, "XY-9 merges") }) {
		t.Errorf("DEV-1 comments = %q, want the Applied: comment to say it waits for XY-9 to merge", c)
	}
}

// The architect gave no order, but
// the option the person chose names the wait in words; afm reads it and
// holds the ticket for it all the same.
func TestAnAnswerNamingAMergeInWordsHoldsTheTicketForIt(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "How should DEV-1 get past the leak?", Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"},
		Options:     []string{"resume DEV-1 only after XY-9's billing_test.go leak fix merges, then merge main and re-run the check", "Skip the check"},
		Recommended: 1, Reason: "the leak is XY-9's"})
	if err != nil {
		t.Fatal(err)
	}
	held := mergeWaitApplied(t, r, d, &fakeArchitect{apply: plan.Applied{Reason: "nothing to rewrite"}})

	if want := fmt.Sprintf("waits for XY-9 to merge (decision %d)", d.ID); held.State != StateHeld || held.Waits != want {
		t.Errorf("DEV-1 = %q waiting %q, want held waiting %q", held.State, held.Waits, want)
	}
	if len(r.resumes()) != 0 {
		t.Errorf("resumes = %q, want none before XY-9 merges", r.resumes())
	}
}

// mergeWaitApplied runs the rig's run until the answer to d, applied by
// architect a, is carried out, then stops the run and returns DEV-1 as it
// was left.
func mergeWaitApplied(t *testing.T, r *rig, d store.PersonDecision, a *fakeArchitect) store.Ticket {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := r.brokered(t, 1, a)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	passes(t, r, 3)
	r.answerAndApply(t, d.ID)
	passes(t, r, 3)
	cancel()
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want stopped", err)
	}
	return r.ticket(t, "DEV-1")
}

// A continued run keeps a ticket waiting for another's merge held, even
// with no stall left to say why: only that merge resumes it.
func TestContinuingARunKeepsATicketWaitingForAMergeHeld(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	ctx := context.Background()
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateHeld,
		Waits: DecisionMergeWaits("XY-9", 6), Branch: "afm/dev-1", PR: 100, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	s.carryOn(ctx, l)
	if _, ok := l.continuing["DEV-1"]; ok || !l.seen["DEV-1"] {
		t.Errorf("DEV-1 continuing = %v, seen = %v; want it kept held", ok, l.seen["DEV-1"])
	}
}

// An answer that ends "then merge main and
// re-run the check" is a rerun after a merge it waits for, not a CI rerun
// now. afm took it for one, reran nothing and marked it applied, leaving
// the ticket held with nothing waiting.
func TestAnAnswerWaitingForAMergeIsNotACIRerun(t *testing.T) {
	t.Parallel()
	d := store.PersonDecision{ID: 6, State: store.PersonDecisionAnswered, Asker: "architect", Tickets: []string{"XY-4766"}, Hold: []string{"XY-4766"},
		Options: []string{"Re-run CI", "resume XY-4766 only after XY-4770's telos_billing_test.go leak fix merges, then merge main and re-run the check"}}
	for answer, want := range map[int]bool{1: true, 2: false} {
		d.Answer = answer
		if got := rerunsCI(d); got != want {
			t.Errorf("option %d: rerunsCI = %v, want %v", answer, got, want)
		}
	}
}

// The wait reads back as the ticket it waits for and the decision, open
// until that ticket is closed without merging.
func TestDecisionMergeWaitReadsBack(t *testing.T) {
	t.Parallel()
	open, ok := DecisionMergeWait(DecisionMergeWaits("XY-4770", 6))
	if !ok || open != (DecisionMerge{After: "XY-4770", Decision: 6}) {
		t.Errorf("open wait = %+v, %v", open, ok)
	}
	closed, ok := DecisionMergeWait(ClosedMergeWaits("XY-4770", 6, "XY-4770's pull request #1871 was closed without merging"))
	if !ok || closed != (DecisionMerge{After: "XY-4770", Decision: 6, Closed: true}) {
		t.Errorf("closed wait = %+v, %v", closed, ok)
	}
	if _, ok := DecisionMergeWait("waits for XY-9 (run 4) to merge"); ok {
		t.Error("a blocker wait read as a decision's merge wait")
	}
}
