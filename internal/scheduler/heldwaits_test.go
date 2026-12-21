package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// heldWithABlocker leaves key held for a person once,
// then, after a resume no build took, held at the run's end for what it
// waited for. The stall is not its last word any more.
func heldWithABlocker(t *testing.T, r *rig, s *Scheduler, key, why string) {
	t.Helper()
	r.stallEvent(t, key, EventStallHeld, heldFor(errors.New("builder reported blocked: needs its ticket request"), "needs a person"))
	l := newLoop()
	l.waits[key] = why
	s.holdWaits(context.Background(), l)
	if tk := r.ticket(t, key); tk.State != StateHeld || tk.Waits != why {
		t.Fatalf("%s = %s (%q), want held for %q", key, tk.State, tk.Waits, why)
	}
}

// startedIn reports whether key started building, letting its build finish.
func startedIn(t *testing.T, l *loop, key string) bool {
	t.Helper()
	if !l.inflight[key] {
		return false
	}
	select {
	case <-l.results:
	case <-time.After(waitLimit):
		t.Fatalf("%s's build did not finish", key)
	}
	return true
}

// A ticket held at the run's end behind its blockers is listed again when
// the run continues, and starts on the poll after its blockers close.
func TestHeldTicketBehindABlockerIsRequeuedWhenTheBlockerCloses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	heldWithABlocker(t, r, s, "DEV-1", "waits for its blocker DEV-9")
	r.tracker.state["DEV-1"] = "Backlog"
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-1"), By: []string{"DEV-9"}}}
	l := newLoop()
	s.carryOn(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if startedIn(t, l, "DEV-1") {
		t.Fatal("DEV-1 started while DEV-9 still blocks it")
	}

	r.tracker.mu.Lock()
	r.tracker.state["DEV-1"], r.tracker.blocked = "Todo", nil
	r.tracker.mu.Unlock()
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}

	if !startedIn(t, l, "DEV-1") {
		t.Errorf("DEV-1 = %s, want it building once its blocker closed", r.ticket(t, "DEV-1").State)
	}
}

// A ticket held at the run's end behind another's lease on a surface it
// produces starts on the poll after the lease is released.
func TestHeldTicketBehindALeaseIsRequeuedWhenTheLeaseIsReleased(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	r.linkSurface(t, "docs.postman", []string{"internal/postman/**"}, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	r.tracker.state["DEV-2"] = "In Progress"
	heldWithABlocker(t, r, s, "DEV-1", "waits for a surface it produces")
	l := newLoop()
	s.carryOn(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if startedIn(t, l, "DEV-1") {
		t.Fatal("DEV-1 started while DEV-2 holds docs.postman")
	}

	if _, err := r.store.ReleaseTicketLeases(ctx, r.runID, "DEV-2", "its pull request only waits"); err != nil {
		t.Fatal(err)
	}
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}

	if !startedIn(t, l, "DEV-1") {
		t.Errorf("DEV-1 = %s, want it building once DEV-2's lease was released", r.ticket(t, "DEV-1").State)
	}
}

// heldInLoop holds key in the running loop as a stall for cause left it.
func heldInLoop(t *testing.T, r *rig, l *loop, key string, cause error) {
	t.Helper()
	r.stallEvent(t, key, EventStallHeld, heldFor(cause, "no builder can fix this"))
	savedBefore(t, r, r.runID, store.Ticket{Key: key, State: StateHeld, Attempts: 1}, "")
	r.tracker.state[key] = "In Progress"
	l.seen[key], l.left[key] = true, true
}

// A ticket the running loop held for a stack that would not come up is
// requeued on the next poll, once a start: one that fails again stays held.
func TestTicketHeldForTheStackIsRequeuedOnTheNextPoll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-3")
	s := r.scheduler(t, 1)
	planned(s, "DEV-3")
	l := newLoop()
	heldInLoop(t, r, l, "DEV-3", errStackDown)

	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-3") {
		t.Fatalf("DEV-3 = %s, want it built again after its stack hold", r.ticket(t, "DEV-3").State)
	}

	delete(l.inflight, "DEV-3")
	heldInLoop(t, r, l, "DEV-3", errStackDown)
	s.polled(ctx, l)
	if !l.seen["DEV-3"] || r.tracker.stateOf("DEV-3") != "In Progress" {
		t.Error("DEV-3 was requeued twice in one start; a stack that keeps failing must stay held")
	}
}

// Holds for a person stay held however many polls come: an open decision,
// even on a stack hold, and the builder reporting blocked.
func TestTicketHeldForAPersonStaysHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138", "DEV-2")
	s := r.scheduler(t, 2)
	s.d.Decisions = r.store
	planned(s, "DEV-138", "DEV-2")
	fileHold(t, r)
	l := newLoop()
	heldInLoop(t, r, l, "DEV-138", errStackDown)
	heldInLoop(t, r, l, "DEV-2", errors.New("builder reported blocked: needs a schema"))

	for range 3 {
		s.polled(ctx, l)
		if err := s.launchReady(ctx, l); err != nil {
			t.Fatal(err)
		}
	}

	for _, k := range []string{"DEV-138", "DEV-2"} {
		if startedIn(t, l, k) || !l.seen[k] {
			t.Errorf("%s was requeued, want it held for a person", k)
		}
		if tk := r.ticket(t, k); tk.State != StateHeld {
			t.Errorf("%s = %s, want held", k, tk.State)
		}
		if st := r.tracker.stateOf(k); st != "In Progress" {
			t.Errorf("%s moved to %s in the tracker, want it left in progress", k, st)
		}
	}
}

// A consumer held because no producer of its unfrozen surface would build
// is requeued once a producer may build again.
func TestTicketHeldForItsProducerIsRequeuedOnceTheProducerMayBuild(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 2)
	planned(s, "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	l := newLoop()
	l.known["DEV-2"] = readyTicket("DEV-2")
	if s.contractsFrozen(ctx, l, "DEV-2") || !l.seen["DEV-2"] {
		t.Fatal("DEV-2 was not held for its producer; the shape needs the hold")
	}

	s.polled(ctx, l)
	if !l.seen["DEV-2"] {
		t.Fatal("DEV-2 was requeued while no producer of api may build")
	}

	l.known["DEV-1"] = readyTicket("DEV-1")
	s.polled(ctx, l)
	if l.seen["DEV-2"] {
		t.Error("DEV-2 still held once its producer DEV-1 may build")
	}
}

// The cycle check sees held tickets: DEV-2, held for its stack, waits for
// DEV-1's conflict set while DEV-1's paused builder waits for DEV-2's
// lease. The poll breaks the cycle for DEV-1, which has started building
// and so is nearer to merging: DEV-2's lease goes to it.
func TestCycleCheckIncludesHeldTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "core", Paths: []string{"internal/core/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Size: plan.SizeL, Produces: []string{"core"}}, {Key: "DEV-2", Size: plan.SizeS, Produces: []string{"core"}}}, nil)
	s := r.planned(t, 2, p)
	r.linkSurface(t, "api", []string{"internal/api/**"}, map[string]string{"DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.claimWaits["DEV-1"] = &claimWait{t: readyTicket("DEV-1"), waits: []store.LeaseWait{r.claim(t, "DEV-1", "api", "DEV-2")}}
	heldInLoop(t, r, l, "DEV-2", errStackDown)

	s.polled(ctx, l)

	if got := r.granted(t, "DEV-2"); len(got) != 0 {
		t.Errorf("DEV-2 still holds %v: the cycle check did not see the held ticket", got)
	}
}
