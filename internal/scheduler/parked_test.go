package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// parkedByDecision runs the rig's run until the answer to the decision
// holding DEV-1 parks it out of the run, then stops the run. It returns the
// decision.
func parkedByDecision(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	d := holdDEV1(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Park: []string{"DEV-1"}, Reason: "its input file does not exist yet"}})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	passes(t, r, 3)
	r.answerAndApply(t, d.ID)
	cancel()
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("first start = %v, want stopped", err)
	}
	return d
}

// addByHand records a person adding key to the run, as afm run --continue
// <run> --ticket <key> does.
func addByHand(t *testing.T, r *rig, key string) {
	t.Helper()
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventTicketAdded, Subject: key, Body: "naresh"}); err != nil {
		t.Fatal(err)
	}
}

// builderTook reports whether a builder started or resumed for key.
func builderTook(r *rig, key string) bool {
	r.builder.mu.Lock()
	defer r.builder.mu.Unlock()
	for _, q := range append(slices.Clone(r.builder.starts), r.builder.resumes...) {
		if keyOf(q.Dir) == key || q.SessionID == "sess-"+key {
			return true
		}
	}
	return false
}

// A ticket an answered decision parks out of the run is
// not resumed: it stays held, parked with the decision's number, and the
// tracker is left as it was.
func TestADecisionThatParksATicketLeavesItHeld(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := parkedByDecision(t, r)

	tk := r.ticket(t, "DEV-1")
	if tk.State != StateHeld || !strings.Contains(tk.Waits, fmt.Sprintf("parked by decision %d", d.ID)) {
		t.Errorf("DEV-1 = %q waiting %q, want held, parked by decision %d", tk.State, tk.Waits, d.ID)
	}
	if st := r.tracker.stateOf("DEV-1"); st != "In Progress" {
		t.Errorf("DEV-1 is %q in the tracker, want it left In Progress", st)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("builder resumed with %q, want none", got)
	}
	if steps := r.applySteps(t, "DEV-1"); steps[StepParked].Decision != d.ID {
		t.Errorf("DEV-1 steps = %+v, want it parked by decision %d", steps, d.ID)
	}
}

// Continuing the run with another ticket added does not
// queue the parked ticket again; it stays held, parked, and no builder
// starts for it.
func TestContinuingARunKeepsATicketParkedByADecisionOut(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	r.tracker.add(readyTicket("DEV-3"))
	d := parkedByDecision(t, r)
	addByHand(t, r, "DEV-3")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := r.scheduler(t, 2)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2", "DEV-3")
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-3", StateReview, "")
	passes(t, r, 3)
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateHeld || !strings.Contains(tk.Waits, fmt.Sprintf("parked by decision %d", d.ID)) {
		t.Errorf("DEV-1 = %q waiting %q, want still held, parked by decision %d", tk.State, tk.Waits, d.ID)
	}
	if builderTook(r, "DEV-1") {
		t.Error("a builder started for DEV-1, parked out of the run")
	}
	cancel()
	_ = finish(t, done)
}

// A parked ticket stays out even when an earlier decision's resume of it
// was never taken: the park is the newer word.
func TestContinuingKeepsAParkedTicketOutOverAnUntakenDecisionResume(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	parkedByDecision(t, r)
	ctx := context.Background()
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "Naresh",
		Reason: reasonHeldForDecision + "3: Keep the retry in DEV-1?"}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	l := newLoop()
	s.carryOn(ctx, l)
	if _, ok := l.continuing["DEV-1"]; ok || !l.seen["DEV-1"] || !Parked(r.ticket(t, "DEV-1")) {
		t.Errorf("DEV-1 continuing = %v, seen = %v, %+v; want it kept parked", ok, l.seen["DEV-1"], r.ticket(t, "DEV-1"))
	}
}

// A person naming a parked ticket while its run is running brings it back
// at the next poll.
func TestNamingAParkedTicketInARunningRunBringsItBack(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Park: []string{"DEV-1"}, Reason: "its input file does not exist yet"}})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	passes(t, r, 3)
	r.answerAndApply(t, d.ID)
	passes(t, r, 3)
	if builderTook(r, "DEV-1") {
		t.Fatal("a builder took DEV-1 before anyone named it")
	}
	addByHand(t, r, "DEV-1")
	waitFor(t, "DEV-1 built again", func() bool { return builderTook(r, "DEV-1") })
	cancel()
	_ = finish(t, done)
}

// Naming the parked ticket when continuing the run brings it back: it is
// built again on its branch.
func TestNamingAParkedTicketBringsItBack(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	parkedByDecision(t, r)
	addByHand(t, r, "DEV-1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if tk := r.ticket(t, "DEV-1"); !builderTook(r, "DEV-1") || tk.Branch != "afm/dev-1" || tk.PR != 100 {
		t.Errorf("DEV-1 = %+v, want built again on afm/dev-1 toward pull request 100", tk)
	}
	cancel()
	_ = finish(t, done)
}

// afm resume brings a parked ticket back too: once resumed it is no longer
// parked, so continuing the run builds it.
func TestResumingAParkedTicketBringsItBack(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	parkedByDecision(t, r)
	ctx := context.Background()
	tk := r.ticket(t, "DEV-1")
	if _, err := ResumeTicket(ctx, r.tracker, r.store, "Todo", false, tk, store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "ana", Note: "the file arrived"}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	l := newLoop()
	s.carryOn(ctx, l)
	if _, ok := l.continuing["DEV-1"]; !ok || l.seen["DEV-1"] {
		t.Errorf("DEV-1 continuing = %v, seen = %v; want it built again", ok, l.seen["DEV-1"])
	}
}
