package scheduler

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// movedRetryRig is the old run of DEV-1 with a retry pending, paused on
// plan usage as waitOnUsage leaves it, its row then moved to a new run.
func movedRetryRig(t *testing.T) (*rig, *Scheduler, *loop) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	l.seen["DEV-1"] = true
	l.retries["DEV-1"] = &stalled{t: readyTicket("DEV-1"), attempt: 1, usage: true, cause: errors.New("plan usage over the limit")}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateQueued, Waits: "waits on plan usage"}); err != nil {
		t.Fatal(err)
	}
	next, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := r.store.MoveTicketToRun(ctx, next.ID, "DEV-1"); err != nil || len(moved) != 1 {
		t.Fatalf("move DEV-1 = %v, %v; want it moved from run %d", moved, err, r.runID)
	}
	return r, s, l
}

// A ticket whose retry waits on plan usage in its old run, moved
// to a new plan's run meanwhile, gets no builder in the old run, whether
// the old run polls first or goes straight to its retries, and the old
// run leaves its row moved.
func TestAMovedTicketsPendingRetryStartsNoBuilderInItsOldRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, polled := range []bool{true, false} {
		r, s, l := movedRetryRig(t)
		if polled {
			if err := s.launchReady(ctx, l); err != nil {
				t.Fatal(err)
			}
		}
		s.launchRetries(ctx, l)
		if l.inflight["DEV-1"] || len(r.builder.starts)+len(r.builder.resumes) != 0 {
			t.Errorf("polled %v: the old run started DEV-1's retry after it moved", polled)
		}
		if l.retries["DEV-1"] != nil {
			t.Errorf("polled %v: the old run still keeps DEV-1's retry", polled)
		}
		s.holdUndecided(ctx, l, nil)
		if got := r.ticket(t, "DEV-1"); got.State != StateMoved {
			t.Errorf("polled %v: DEV-1 in the old run = %s at its end, want it left moved", polled, got.State)
		}
	}
}

// An architect's ruling on a stall that lands after the ticket
// moved to a new plan's run neither queues a retry in the old run nor
// holds the ticket's moved row there.
func TestAStallRuledAfterTheTicketMovedLeavesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, ru := range []plan.Ruling{{Decision: plan.StallRetry, Reason: "try again"}, {Decision: plan.StallHold, Reason: "needs a person"}} {
		r, s, l := movedRetryRig(t)
		st := l.retries["DEV-1"]
		delete(l.retries, "DEV-1")
		s.stallRuled(ctx, l, st, ruled{ruled: ru})
		if l.retries["DEV-1"] != nil {
			t.Errorf("%s: the old run queued a retry of DEV-1 after it moved", ru.Decision)
		}
		if got := r.ticket(t, "DEV-1"); got.State != StateMoved {
			t.Errorf("%s: DEV-1 in the old run = %s, want it left moved", ru.Decision, got.State)
		}
	}
}

// A ticket resumed with --replan in an old run, still running, is planned
// again in a new run, which gives it a surface the old plan did not. Once
// the new plan takes it, the old run no longer builds it, and the new run
// builds it once, with its own plan's lease.
func TestARePlannedTicketBuildsOnceInTheNewRunWithItsLeases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	old := r.runID
	oldS := r.scheduler(t, 1)
	planned(oldS, "DEV-1")
	oldL := newLoop()
	// The old run has it queued, waiting for a builder: at its next poll it
	// would start it.
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: old, Key: "DEV-1", State: StateQueued, Waits: WaitBuilder}); err != nil {
		t.Fatal(err)
	}

	next, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	// The new run's plan is approved with it, as the server does.
	moved, err := r.store.MoveTicketToRun(ctx, next.ID, "DEV-1")
	if err != nil || !slices.Equal(moved, []int64{old}) {
		t.Fatalf("move DEV-1 to run %d = %v, %v; want moved from run %d", next.ID, moved, err, old)
	}

	if err := oldS.launchReady(ctx, oldL); err != nil {
		t.Fatal(err)
	}
	if oldL.inflight["DEV-1"] {
		t.Fatalf("run %d started DEV-1, which moved to run %d", old, next.ID)
	}
	if got := r.ticket(t, "DEV-1"); got.State != StateMoved || got.MovedTo != next.ID {
		t.Errorf("DEV-1 in run %d = %+v; want it left moved to run %d", old, got, next.ID)
	}

	r.runID = next.ID
	r.linkSurface(t, "cfx_end_rows", []string{"repository/**"}, map[string]string{"DEV-1": store.RelProduces})
	newS := r.scheduler(t, 1)
	planned(newS, "DEV-1")
	newL := newLoop()
	if err := newS.launchReady(ctx, newL); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, newL, "DEV-1") {
		t.Fatalf("DEV-1 = %s in run %d, want it building", r.ticket(t, "DEV-1").State, next.ID)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 1 {
		t.Errorf("%d builder turns, want one, in run %d", n, next.ID)
	}
	if got := r.granted(t, "DEV-1"); !slices.Contains(got, "cfx_end_rows") {
		t.Errorf("DEV-1's leases in run %d = %v, want cfx_end_rows from its new plan", next.ID, got)
	}
}
