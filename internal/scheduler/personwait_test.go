package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var cpuBusy = capacity.Verdict{Check: capacity.CheckCPU, Reason: "CPU idle 0% is under the floor of 25%"}

// The run's first ticket waits for capacity and its
// second waits for the first. The run keeps polling and builds both once
// the machine has room again, rather than ending as if they were held.
func TestARunWaitingForCapacityAndASameRunBlockerKeepsGoing(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.block(readyTicket("DEV-2"), "DEV-1")
	c := &fakeCapacity{verdicts: []capacity.Verdict{cpuBusy, cpuBusy, cpuBusy, cpuBusy}}
	s := r.withCapacity(t, 1, c)
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("started %s, want DEV-1 once there was room", got)
	}
	// The tracker lists DEV-2 ready once DEV-1 is done; the run is still
	// there to start it.
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("started %s, want DEV-2 once DEV-1 merged", got)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, key).State; got != StateDone {
			t.Errorf("%s = %q, want done", key, got)
		}
	}
}

// The run's last ticket waits for capacity after the first is built: the
// run waits with it, saying it waits for capacity, and builds it once the
// gate passes.
func TestARunsLastTicketWaitsForCapacityThenBuilds(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	c := &fakeCapacity{verdicts: []capacity.Verdict{{}, cpuBusy, cpuBusy}}
	s := r.withCapacity(t, 1, c)
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	first := started(t, r)
	close(r.builder.release)
	last := started(t, r)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v; want it to wait for room, then build", err)
	}
	for _, key := range []string{first, last} {
		if got := r.ticket(t, key).State; got != StateDone {
			t.Errorf("%s = %q, want done", key, got)
		}
	}
	evs := capacityEvents(t, r, last)
	kinds := make([]string, len(evs))
	for i, e := range evs {
		kinds[i] = e.Kind
	}
	if want := []string{EventCapacityWaiting, EventCapacityCleared}; !slices.Equal(kinds, want) {
		t.Errorf("%s capacity events = %v, want %v", last, kinds, want)
	}
	held, err := r.store.ListSubjectEvents(context.Background(), r.runID, last, EventHeldWaiting)
	if err != nil || len(held) != 0 {
		t.Errorf("%s held-waiting events = %v (%v), want none: it waited for capacity", last, held, err)
	}
}

// A run whose only ticket waits on a blocker
// outside it stays running, says the blocker is outside the run, and
// starts the ticket once the tracker lists it ready, with nobody
// continuing it. That holds whether the blocker is in no run of afm's or
// in one that stopped.
func TestARunWaitsForABlockerOutsideIt(t *testing.T) {
	t.Parallel()
	for name, elsewhere := range map[string]bool{"in no run": false, "held in a stopped run": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			blockerOutside(t, elsewhere)
		})
	}
}

func blockerOutside(t *testing.T, elsewhere bool) {
	t.Helper()
	r := newRig(t)
	r.tracker.block(readyTicket("DEV-1"), "XY-9")
	if elsewhere {
		blockerIn(t, r, store.Ticket{Key: "XY-9", State: StateHeld}, store.RunStopped)
	}
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	done := runAsync(context.Background(), s)
	waitForTicket(t, r, "DEV-1", StateQueued, "waits for its blocker XY-9 (outside this run)")
	stillRunning(t, r, done, 3)
	r.tracker.unblock("DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want built once XY-9 was done", got)
	}
}

// A ticket whose blocker is a ticket of the same run held for a person
// waits for that person too, so the run ends.
func TestARunEndsWhenItsBlockerHereIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	r.tracker.block(readyTicket("DEV-2"), "DEV-1")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	l := newLoop()
	l.seen["DEV-1"] = true
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !s.ends(ctx, l) {
		t.Error("run stays open, want it ended: DEV-2 waits on DEV-1, held for a person")
	}
}
