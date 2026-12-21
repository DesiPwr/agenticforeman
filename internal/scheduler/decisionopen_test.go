package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A stalled ticket held for a person with a decision
// filed for it keeps the run open once every other ticket is done, so the
// answer is applied by the run itself rather than recorded and dropped.
func TestARunWithAHeldTicketWaitingOnADecisionStaysOpen(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "retry it"}})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	passes(t, r, 3)
	r.personMerges(t, "DEV-2")
	waitForTicket(t, r, "DEV-2", StateDone, "")
	stillRunning(t, r, done, 5)

	r.answerAndApply(t, d.ID)
	waitFor(t, "DEV-1's builder resumed", func() bool { return len(r.resumes()) > 0 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A ticket added to the run after its last poll keeps the run from ending
// until a poll takes it in, as one parked ticket named with afm run
// --continue --ticket is brought back only at a poll; such an add
// was once lost to an end in between.
func TestARunDoesNotEndBeforeAPollTakesInAnAddedTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.scheduler(t, 1)
	ctx := context.Background()
	l := newLoop()
	if _, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventTicketAdded, Subject: "DEV-9", Body: "Naresh"}); err != nil {
		t.Fatal(err)
	}
	if s.ends(ctx, l) {
		t.Fatal("the run ended with DEV-9 added since its last poll")
	}
	s.polled(ctx, l)
	if !s.ends(ctx, l) {
		t.Error("the run did not end once a poll took in the added ticket and nothing was left")
	}
}

// stillRunning waits for n more scheduler passes, failing at once if the
// run ends first.
func stillRunning(t *testing.T, r *rig, done chan error, n int) {
	t.Helper()
	lists := func() int {
		r.tracker.mu.Lock()
		defer r.tracker.mu.Unlock()
		return r.tracker.lists
	}
	from := lists()
	deadline := time.Now().Add(waitLimit)
	for lists() < from+n {
		select {
		case err := <-done:
			t.Fatalf("run ended (%v) while a ticket waits on an open decision", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d scheduler passes", n)
		}
	}
}
