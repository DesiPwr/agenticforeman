package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stalledInRun is a run whose DEV-1 stalled, as a web ticket does
// when its repo is not in the run: in progress in the tracker, its
// work kept on its branch, the run no longer building it.
func stalledInRun(t *testing.T) (*rig, *Scheduler, *loop) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Progress"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateStalled, Branch: "afm/dev-1", Attempts: 1}, "")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	s.carryOn(context.Background(), l)
	return r, s, l
}

// Afm drop takes a stalled ticket out of its run, and the ticket
// goes back to the tracker's ready state, so another run can plan it.
func TestDroppingAStalledTicketSendsItBackToReady(t *testing.T) {
	t.Parallel()
	if !Droppable(store.Ticket{State: StateStalled}) {
		t.Fatal("a stalled ticket is not droppable")
	}
	r, s, l := stalledInRun(t)
	askDrop(t, r, "DEV-1", "its repo is not in the run")
	s.takeDrops(context.Background(), l)
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateDropped || !strings.Contains(tk.Waits, "its repo is not in the run") || tk.Branch != "afm/dev-1" {
		t.Errorf("DEV-1 = %+v, want dropped saying why, its branch kept", tk)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
		t.Errorf("DEV-1 in the tracker = %q, want back in Todo", got)
	}
}

// Afm hold holds a stalled ticket for the operator, its work
// kept, until afm resume brings it back.
func TestHoldingAStalledTicketHoldsIt(t *testing.T) {
	t.Parallel()
	if !HoldsQueuedOrBuilding(store.Ticket{State: StateStalled}) {
		t.Fatal("a stalled ticket cannot be held")
	}
	r, s, l := stalledInRun(t)
	askHold(t, r, "DEV-1", "plan it in the web run")
	s.takeHolds(context.Background(), l)
	tk := r.ticket(t, "DEV-1")
	if !OperatorHeld(tk) || !strings.Contains(tk.Waits, "plan it in the web run") || tk.Branch != "afm/dev-1" || tk.Attempts != 1 {
		t.Errorf("DEV-1 = %+v, want held by the operator, its branch and attempts kept", tk)
	}
}

// A ticket the tracker closed is out of the run, and stays as the tracker
// has it: only a drop by a person sends a ticket back to ready.
func TestATicketClosedInTheTrackerStaysClosed(t *testing.T) {
	t.Parallel()
	r, s, l := stalledInRun(t)
	if err := r.tracker.MoveTo(context.Background(), "DEV-1", "Canceled"); err != nil {
		t.Fatal(err)
	}
	tk := r.ticket(t, "DEV-1")
	s.drop(context.Background(), l, tk, ClosedWaits("Canceled"), DropAsked{Status: "Canceled"})
	if got := r.tracker.stateOf("DEV-1"); got != "Canceled" {
		t.Errorf("DEV-1 in the tracker = %q, want still Canceled", got)
	}
}

// answerOnlyDrop answers drop to the one open drop question on key, then
// carries out the answer.
func answerOnlyDrop(t *testing.T, r *rig, s *Scheduler, l *loop, key string) {
	t.Helper()
	ctx := context.Background()
	ds := openDrops(t, r, key)
	if len(ds) != 1 {
		t.Fatalf("open drop decisions on %s = %+v, want one", key, ds)
	}
	if _, err := decision.Answer(ctx, r.store, ds[0].ID, "1", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyDrops(ctx, l)
	if tk := r.ticket(t, key); tk.State != StateDropped {
		t.Fatalf("%s = %q, want dropped", key, tk.State)
	}
}

// A ticket the tracker closed with an open pull request, dropped through
// afm's inbox question, stays as the tracker has it too: the answer
// carries the closed status, so the drop does not reopen it.
func TestATicketClosedInTheTrackerDroppedByDecisionStaysClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 7, Waits: "held by naresh: x"}, "")
	if err := r.tracker.MoveTo(ctx, "DEV-1", "Canceled"); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	l := newLoop()
	s.syncClosed(ctx, l)
	answerOnlyDrop(t, r, s, l, "DEV-1")
	if got := r.tracker.stateOf("DEV-1"); got != "Canceled" {
		t.Errorf("DEV-1 in the tracker = %q, want still Canceled", got)
	}
}

// An operator's afm drop of a ticket with an open pull request, answered
// drop in the inbox, sends the ticket back to ready like any other drop.
func TestAnOperatorDropAnsweredByDecisionGoesBackToReady(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Progress"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 7, Waits: "held by naresh: x"}, "")
	askDrop(t, r, "DEV-1", "wrong repo")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	l := newLoop()
	s.takeDrops(ctx, l)
	answerOnlyDrop(t, r, s, l, "DEV-1")
	if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
		t.Errorf("DEV-1 in the tracker = %q, want back in Todo", got)
	}
}
