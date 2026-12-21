package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeCapacity answers each check with the next verdict, then with room,
// and records what it was asked.
type fakeCapacity struct {
	mu       sync.Mutex
	verdicts []capacity.Verdict
	calls    [][2]int // live, starting
}

func (f *fakeCapacity) Check(_ context.Context, live, starting int) capacity.Verdict {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [2]int{live, starting})
	if len(f.verdicts) == 0 {
		return capacity.Verdict{}
	}
	v := f.verdicts[0]
	f.verdicts = f.verdicts[1:]
	return v
}

func (f *fakeCapacity) asked() [][2]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (r *rig) withCapacity(t *testing.T, builders int, c Capacity) *Scheduler {
	t.Helper()
	s := r.scheduler(t, builders)
	s.d.Capacity = c
	return s
}

func capacityEvents(t *testing.T, r *rig, subject string) []store.Event {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, subject, CapacityEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestFailedCapacityCheckWaitsForTheNextTickAndSaysWhy(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	memory := capacity.Verdict{Check: capacity.CheckMemory, Reason: "free memory would be 900 MiB after the new sandbox"}
	load := capacity.Verdict{Check: capacity.CheckLoad, Reason: "load average 9.00 is at or over the cap of 8.00"}
	// The same reason twice is said once; a new reason is said again.
	c := &fakeCapacity{verdicts: []capacity.Verdict{memory, memory, load}}
	if err := r.withCapacity(t, 1, c).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v; want it to wait for room, then build", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want done once there was room", got)
	}
	if len(c.asked()) != 4 {
		t.Errorf("checked %d times, want 4 (three waits, then room)", len(c.asked()))
	}
	evs := capacityEvents(t, r, "DEV-1")
	kinds := make([]string, len(evs))
	for i, e := range evs {
		kinds[i] = e.Kind
	}
	want := []string{EventCapacityWaiting, EventCapacityWaiting, EventCapacityCleared}
	if !slices.Equal(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	var b capacityBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil || b.Check != capacity.CheckMemory || b.Reason != memory.Reason {
		t.Errorf("first event body = %s, want the memory check and its reason", evs[0].Body)
	}
	if state, why := CapacityState(evs[:2]); state != CapacityWaiting || why != load.Reason {
		t.Errorf("CapacityState while waiting = %q, %q; want waiting with the load reason", state, why)
	}
	if state, why := CapacityState(evs); state != CapacityCleared || why != "" {
		t.Errorf("CapacityState once started = %q, %q; want cleared", state, why)
	}
	// A free builder was there all along, so the scaler was not asked for one.
	if got := r.slotState(t, "DEV-1"); got != "" {
		t.Errorf("DEV-1 waits for a %q slot, want none: it waited for capacity", got)
	}
}

func TestCapacityIsAskedWithLiveAndStartingSandboxes(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.builder.hold = true
	c := &fakeCapacity{}
	done := runAsync(context.Background(), r.withCapacity(t, 3, c))
	for range 3 {
		started(t, r)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// One pass starts all three, so each counts the ones started before it.
	if got, want := c.asked(), [][2]int{{0, 0}, {1, 1}, {2, 2}}; !slices.Equal(got, want) {
		t.Errorf("capacity asked (live, starting) %v, want %v", got, want)
	}
}

func TestNoRoomWaitsForTheNextTickWithAFreshStartCount(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.builder.hold = true
	sandboxes := capacity.Verdict{Check: capacity.CheckSandboxes, Reason: "1 live sandboxes, at max_sandbox 1"}
	c := &fakeCapacity{verdicts: []capacity.Verdict{{}, sandboxes, sandboxes}}
	done := runAsync(context.Background(), r.withCapacity(t, 3, c))
	started(t, r)
	waitFor(t, "a check on the next tick", func() bool { return len(c.asked()) >= 3 })
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := c.asked()
	// DEV-1 starts; DEV-2 finds no room, so DEV-3 is not asked about in
	// that pass; on the next tick DEV-1 is live but no longer starting.
	if want := [][2]int{{0, 0}, {1, 1}, {1, 0}}; !slices.Equal(got[:3], want) {
		t.Errorf("capacity asked (live, starting) %v, want it to begin %v", got, want)
	}
}

func TestWeeklyCapStopsTheRunCleanly(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	weekly := capacity.Verdict{Check: capacity.CheckWeekly, Stop: true, Reason: "weekly plan usage 96% is at or over its cap of 95%; the run stops"}
	err := r.withCapacity(t, 1, &fakeCapacity{verdicts: []capacity.Verdict{weekly}}).Run(context.Background())
	if !errors.Is(err, ErrWeeklyCap) {
		t.Fatalf("Run err = %v, want ErrWeeklyCap", err)
	}
	if len(r.builder.starts) != 0 {
		t.Errorf("started %d builders over the weekly cap, want none", len(r.builder.starts))
	}
	evs := capacityEvents(t, r, "DEV-1")
	if len(evs) != 1 || evs[0].Kind != EventCapacityStopped {
		t.Fatalf("events = %+v, want one %s", evs, EventCapacityStopped)
	}
	if state, why := CapacityState(evs); state != CapacityStopped || why != weekly.Reason {
		t.Errorf("CapacityState = %q, %q; want stopped with the reason", state, why)
	}
}

func TestWeeklyCapLetsRunningBuildsFinish(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	weekly := capacity.Verdict{Check: capacity.CheckWeekly, Stop: true, Reason: "weekly"}
	c := &fakeCapacity{verdicts: []capacity.Verdict{{}, weekly}}
	done := runAsync(context.Background(), r.withCapacity(t, 2, c))
	started(t, r)
	close(r.builder.release)
	if err := finish(t, done); !errors.Is(err, ErrWeeklyCap) {
		t.Fatalf("Run err = %v, want ErrWeeklyCap", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want done: a running build finishes", got)
	}
}

func TestATicketThatLeavesReadyStopsWaitingForCapacity(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	memory := capacity.Verdict{Check: capacity.CheckMemory, Reason: "low"}
	c := &fakeCapacity{verdicts: slices.Repeat([]capacity.Verdict{memory}, 1000)}
	done := runAsync(context.Background(), r.withCapacity(t, 1, c))
	waitFor(t, "a capacity wait", func() bool { return len(c.asked()) > 0 })
	if err := r.tracker.MoveTo(context.Background(), "DEV-1", "Backlog"); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a ticket no longer ready was built")
	}
}

// A CI fix round starts a builder again, so it waits for room like a new
// build: the round runs only once a check passes.
func TestACIFixRoundWaitsForCapacity(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, failedOn("h1", 7, "a_test.go:12: want 1", "a_test.go"))
	// CI stays red on every read until the fix round runs, then passes.
	r.builder.onResume = func(string) {
		ci.mu.Lock()
		defer ci.mu.Unlock()
		ci.statuses = []github.CIStatus{passedOn("h2")}
	}
	load := capacity.Verdict{Check: capacity.CheckLoad, Reason: "load average 9.00 is at or over the cap of 8.00"}
	s.d.Capacity = &fakeCapacity{verdicts: []capacity.Verdict{{}, load}}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := capacityEvents(t, r, "DEV-1")
	if len(evs) != 2 || evs[0].Kind != EventCapacityWaiting || evs[1].Kind != EventCapacityCleared {
		t.Fatalf("capacity events = %+v, want waiting then cleared", evs)
	}
	var round store.Event
	for _, e := range r.ciEvents(t) {
		if e.Kind == EventCIFixRound {
			round = e
		}
	}
	if round.ID == 0 || round.ID < evs[1].ID {
		t.Errorf("fix round event %d, want it after capacity cleared (%d)", round.ID, evs[1].ID)
	}
}

// Base updates, CI fix rounds and contract rebuilds all ask mayUpdate
// before their builder starts, so it checks capacity for each of them.
func TestAnUpdateOfAnOpenPullRequestWaitsForCapacity(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	memory := capacity.Verdict{Check: capacity.CheckMemory, Reason: "free memory would be 900 MiB"}
	weekly := capacity.Verdict{Check: capacity.CheckWeekly, Stop: true, Reason: "weekly 96%"}
	s := r.withCapacity(t, 1, &fakeCapacity{verdicts: []capacity.Verdict{memory, {}, weekly}})
	ctx := context.Background()
	l := newLoop()
	l.waiting["DEV-7"] = waitingPR{pr: 7, t: readyTicket("DEV-7")}

	if s.mayUpdate(ctx, l, "DEV-7") {
		t.Fatal("an update started with no room")
	}
	if state, why := CapacityState(capacityEvents(t, r, "DEV-7")); state != CapacityWaiting || why != memory.Reason {
		t.Errorf("capacity state = %q, %q; want waiting with the memory reason", state, why)
	}
	// A listing while it waits must not forget it: its wait has to clear.
	l.forgetRoomWaits(map[string]bool{})
	if !s.mayUpdate(ctx, l, "DEV-7") {
		t.Fatal("an update did not start once there was room")
	}
	if state, _ := CapacityState(capacityEvents(t, r, "DEV-7")); state != CapacityCleared {
		t.Errorf("capacity state = %q, want cleared", state)
	}
	if s.mayUpdate(ctx, l, "DEV-7") || !errors.Is(l.stopErr, ErrWeeklyCap) {
		t.Errorf("over the weekly cap: stopErr = %v, want ErrWeeklyCap and no update", l.stopErr)
	}
}

func TestRetryWaitsForCapacityToo(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.withCapacity(t, 1, &fakeCapacity{verdicts: []capacity.Verdict{{Check: capacity.CheckLoad, Reason: "busy"}}})
	l := newLoop()
	l.retries["DEV-7"] = &stalled{t: readyTicket("DEV-7")}
	s.launchRetries(context.Background(), l)
	if len(l.inflight) != 0 || l.retries["DEV-7"] == nil {
		t.Fatalf("a retry started with no room: inflight %v", l.inflight)
	}
	if evs := capacityEvents(t, r, "DEV-7"); len(evs) != 1 || evs[0].Kind != EventCapacityWaiting {
		t.Errorf("events = %+v, want one %s", evs, EventCapacityWaiting)
	}
}
