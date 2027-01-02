package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// askHold records an operator's afm hold of key, as the server does.
func askHold(t *testing.T, r *rig, key, reason string) {
	t.Helper()
	body, err := json.Marshal(HoldAsked{By: "naresh", Reason: reason})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventHoldAsked, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// isHeldByOperator waits for key to be held for the operator's reason.
func isHeldByOperator(t *testing.T, r *rig, key, reason string) {
	t.Helper()
	waitFor(t, key+" held by the operator", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, key)
		return err == nil && tk.State == StateHeld && strings.Contains(tk.Waits, "held by naresh: "+reason)
	})
}

// Afm hold keeps a queued ticket from starting without stopping
// the run; the rest of the run goes on.
func TestHoldingAQueuedTicketKeepsItFromStarting(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	<-r.builder.startedCh
	waitForTicket(t, r, "DEV-2", StateQueued, WaitBuilder)

	askHold(t, r, "DEV-2", "its input file is not there yet")
	isHeldByOperator(t, r, "DEV-2", "its input file is not there yet")
	close(r.builder.release)
	// The run ends with DEV-1 done and DEV-2 left held.
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if builderTook(r, "DEV-2") {
		t.Error("a builder started for DEV-2 after the operator held it")
	}
	if tk := r.ticket(t, "DEV-2"); tk.State != StateHeld {
		t.Errorf("DEV-2 = %q, want still held", tk.State)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %q, want done: the run went on", tk.State)
	}
}

// afm hold of a building ticket stops its builder cleanly: the build ends,
// its work is kept, and it is held rather than sent back to the queue.
func TestHoldingABuildingTicketStopsItsBuilder(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	if key := <-r.builder.startedCh; key != "DEV-1" {
		t.Fatalf("%s started first, want DEV-1", key)
	}

	askHold(t, r, "DEV-1", "wrong approach")
	isHeldByOperator(t, r, "DEV-1", "wrong approach")
	// The freed builder takes the next ticket; the run goes on.
	if key := <-r.builder.startedCh; key != "DEV-2" {
		t.Fatalf("%s started next, want DEV-2", key)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-2"); tk.State != StateDone {
		t.Errorf("DEV-2 = %q, want done: the run went on", tk.State)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("DEV-1 = %q, want still held", tk.State)
	}
	wantNoNotes(t, r, "DEV-1")
	if said := r.saidAll(t, "DEV-1"); !strings.Contains(said, "wrong approach") {
		t.Errorf("DEV-1's timeline = %q, want who held it and why", said)
	}
}

// A build on a worker is held as a conductor build is: the ticket read
// building for ever, with no build a hold or a resume could take.
func TestHoldingATicketBuildingOnAWorkerHoldsIt(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	pin(t, r, "DEV-1", "ann-mbp")
	s := r.scheduler(t, 1)
	l := newLoop()
	l.results = make(chan result, 1)
	l.inflight["DEV-1"] = true
	s.launch(context.Background(), l, tracker.Ticket{Key: "DEV-1"}, "ann-mbp")
	workerStarted(t, w)

	s.takeHold(context.Background(), l, "DEV-1", HoldAsked{By: "naresh", Reason: "wrong approach", Asked: 1})
	var res result
	select {
	case res = <-l.results:
	case <-time.After(waitLimit):
		t.Fatal("the hold did not stop the build on the worker")
	}
	s.collect(context.Background(), l, res)

	if res.held == "" {
		t.Errorf("result = %+v; want it held", res)
	}
	if tk := r.ticket(t, "DEV-1"); !OperatorHeld(tk) || !strings.Contains(tk.Waits, "wrong approach") {
		t.Errorf("DEV-1 = %q, waits %q; want held by naresh", tk.State, tk.Waits)
	}
	if l.inflight["DEV-1"] {
		t.Error("DEV-1 still counts as building")
	}
}

// A ticket the operator held stays held when the run is continued, until
// afm resume or naming it brings it back.
func TestContinuingKeepsATicketTheOperatorHeld(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Waits: OperatorHeldWaits("naresh", "wrong approach")}, "")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	l := newLoop()
	s.carryOn(context.Background(), l)
	if !l.seen["DEV-1"] {
		t.Error("DEV-1 would be listed again, want it kept held")
	}
	addByHand(t, r, "DEV-1")
	l = newLoop()
	s.carryOn(context.Background(), l)
	if _, ok := l.continuing["DEV-1"]; !ok {
		t.Error("DEV-1 named by hand is not built again")
	}
}
