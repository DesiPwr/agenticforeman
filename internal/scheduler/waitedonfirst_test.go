package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A is held for B's merge, and B and C share a conflict set with C earlier
// in the plan's order: B goes first, as A waits on it and nobody waits on
// C.
func TestATicketOthersWaitOnStartsBeforeAnEarlierOneInItsConflictSet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s := r.scheduler(t, 2)
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}}, []plan.Ticket{
		{Key: "DEV-1", BuildsOn: []string{"DEV-2"}},
		{Key: "DEV-2", Produces: []string{"s"}},
		{Key: "DEV-3", Produces: []string{"s"}},
	}, nil)
	p.Order = []string{"DEV-3", "DEV-2", "DEV-1"}
	s.d.Plan = p
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-2") || l.inflight["DEV-3"] {
		t.Fatalf("building %v, want DEV-2, which DEV-1 waits on, before DEV-3", l.inflight)
	}
	if got := r.ticket(t, "DEV-3").Waits; got != ConflictWaitText("DEV-2", "s") {
		t.Errorf("DEV-3 waits %q, want it behind DEV-2", got)
	}
}

// A is blocked by B in the tracker, not by the plan, and B and C share a
// conflict set with C earlier in the plan's order: B goes first, as A waits
// on it.
func TestATicketAnotherIsBlockedByStartsBeforeAnEarlierOneInItsConflictSet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.tracker.state["DEV-1"] = "Backlog"
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-1"), By: []string{"DEV-2"}}}
	s := r.scheduler(t, 2)
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}}, []plan.Ticket{
		{Key: "DEV-1"},
		{Key: "DEV-2", Produces: []string{"s"}},
		{Key: "DEV-3", Produces: []string{"s"}},
	}, nil)
	p.Order = []string{"DEV-3", "DEV-2", "DEV-1"}
	s.d.Plan = p
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-2") || l.inflight["DEV-3"] {
		t.Fatalf("building %v, want DEV-2, which blocks DEV-1, before DEV-3", l.inflight)
	}
	if got := r.ticket(t, "DEV-3").Waits; got != ConflictWaitText("DEV-2", "s") {
		t.Errorf("DEV-3 waits %q, want it behind DEV-2", got)
	}
}

// No ticket is held for another: the plan's order alone decides, as before.
func TestWithNobodyWaitingThePlansOrderDecides(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2", "DEV-3")
	s := r.scheduler(t, 2)
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}}, []plan.Ticket{
		{Key: "DEV-2", Produces: []string{"s"}},
		{Key: "DEV-3", Produces: []string{"s"}},
	}, nil)
	p.Order = []string{"DEV-3", "DEV-2"}
	s.d.Plan = p
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-3") || l.inflight["DEV-2"] {
		t.Fatalf("building %v, want DEV-3, first in the plan", l.inflight)
	}
}

// waitedOnShape is a plan's shape: DEV-1 first in the plan, DEV-2
// building on it, DEV-3 sharing x with DEV-1, and DEV-4
// after a stall and DEV-3 is building.
func waitedOnShape(t *testing.T) (*rig, *Scheduler, *loop) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3", "DEV-4")
	s := r.scheduler(t, 2)
	s.d.Plan = plan.Derive([]plan.Surface{
		{Name: "x", Paths: []string{"x/**"}, Design: true},
		{Name: "y", Paths: []string{"y/**"}, Design: true},
	}, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"x", "y"}},
		{Key: "DEV-2", BuildsOn: []string{"DEV-1"}},
		{Key: "DEV-3", Produces: []string{"x"}},
		{Key: "DEV-4", Produces: []string{"y"}},
	}, nil)
	l := newLoop()
	heldInLoop(t, r, l, "DEV-1", errStackDown)
	r.tracker.state["DEV-3"] = "In Progress"
	l.seen["DEV-3"], l.inflight["DEV-3"] = true, true
	return r, s, l
}

// resumeInLoop marks key resumed in the running run as afm resume does.
func resumeInLoop(t *testing.T, r *rig, key string) {
	t.Helper()
	tk := r.ticket(t, key)
	tk.State, tk.Waits = StateResumed, WaitResumeApplied
	if err := r.store.SaveTicket(context.Background(), tk); err != nil {
		t.Fatal(err)
	}
	r.tracker.mu.Lock()
	r.tracker.state[key] = "Todo"
	r.tracker.mu.Unlock()
}

// A resumed ticket first in the plan, waiting behind a building one, keeps
// its place: a later ticket sharing a set with it waits for it rather than
// taking the set, and both say whom they wait for. Once the building one
// is done, the resumed ticket starts first.
func TestAResumedTicketOthersWaitOnKeepsItsPlaceAndSaysWhatItWaitsBehind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l := waitedOnShape(t)
	resumeInLoop(t, r, "DEV-1")
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if l.inflight["DEV-1"] || l.inflight["DEV-4"] {
		t.Fatalf("building %v, want DEV-1 behind DEV-3 and DEV-4 behind DEV-1", l.inflight)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued || tk.Waits != ConflictWaitText("DEV-3", "x") {
		t.Errorf("DEV-1 = %s waiting %q, want queued behind DEV-3 on x", tk.State, tk.Waits)
	}
	if got := r.ticket(t, "DEV-4").Waits; got != ConflictWaitText("DEV-1", "y") {
		t.Errorf("DEV-4 waits %q, want it behind DEV-1 on y", got)
	}

	delete(l.inflight, "DEV-3")
	l.merged["DEV-3"] = true
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-1") || l.inflight["DEV-4"] {
		t.Fatalf("building %v, want the resumed DEV-1 first", l.inflight)
	}
}

// The wait for a ticket others wait on is in the wait graph, so a cycle
// through it is broken. Z (DEV-4) has a pull request open and merges after
// Y (DEV-3), whose contract it uses; X (DEV-2), which A (DEV-1) builds on,
// waits for Z's pull request on s1; Y waits for X on s2. Z waits for Y, Y
// for X, X for Z: afm ends Y's wait, as Y produces what Z waits for, and Y
// starts, as it would without the wait.
func TestACycleThroughAWaitForATicketOthersWaitOnIsBroken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3", "DEV-4")
	r.tracker.state["DEV-4"] = "In Review"
	s := r.scheduler(t, 2)
	s.d.Plan = plan.Derive([]plan.Surface{
		{Name: "c", Paths: []string{"c/**"}, Contract: "docs/c.md"},
		{Name: "s1", Paths: []string{"s1/**"}, Design: true},
		{Name: "s2", Paths: []string{"s2/**"}, Design: true},
	}, []plan.Ticket{
		{Key: "DEV-1", BuildsOn: []string{"DEV-2"}},
		{Key: "DEV-2", Produces: []string{"s1", "s2"}},
		{Key: "DEV-3", Produces: []string{"c", "s2"}},
		{Key: "DEV-4", Produces: []string{"s1"}, Consumes: []string{"c"}},
	}, nil)
	l := newLoop()
	l.seen["DEV-4"] = true
	l.waiting["DEV-4"] = waitingPR{pr: 40, t: readyTicket("DEV-4")}
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if p := s.planNow(); !slices.Contains(p.MergesAfter("DEV-4"), "DEV-3") || slices.Contains(s.heldFor(l, "DEV-4"), "DEV-3") {
		t.Fatalf("DEV-4 merges after %v, want DEV-3 there but not among the merges it is held for", p.MergesAfter("DEV-4"))
	}
	if len(l.inflight) != 0 {
		t.Fatalf("building %v, want DEV-2 behind DEV-4's pull request and DEV-3 behind DEV-2", l.inflight)
	}
	if got := r.ticket(t, "DEV-3").Waits; got != ConflictWaitText("DEV-2", "s2") {
		t.Fatalf("DEV-3 waits %q, want it behind DEV-2", got)
	}

	s.unwindWaits(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-3") {
		t.Fatalf("building %v, want DEV-3 once afm broke the circular wait", l.inflight)
	}
}

// A resumed ticket whose cached reason is the one it had before it was
// held still says, once resumed, what it waits behind: the resume's own
// reason never stays.
func TestAResumedTicketWaitingBehindAnotherNamesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l := waitedOnShape(t)
	l.waits["DEV-1"] = ConflictWaitText("DEV-3", "x")
	resumeInLoop(t, r, "DEV-1")
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued || tk.Waits != ConflictWaitText("DEV-3", "x") {
		t.Errorf("DEV-1 = %s waiting %q, want queued behind DEV-3 on x", tk.State, tk.Waits)
	}
}
