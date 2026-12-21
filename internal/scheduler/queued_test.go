package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A run of three where only the first can start lists the
// other two from the start, queued, each saying why it waits.
func TestEveryPlannedTicketIsListedQueuedWithWhyItWaits(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.surface(t, "s", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces, "DEV-3": store.RelConsumes})
	p := plan.Derive([]plan.Surface{{Name: "s", Design: true}, {Name: "api", Design: true}}, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"s", "api"}},
		{Key: "DEV-2", Produces: []string{"s"}},
		{Key: "DEV-3", Consumes: []string{"api"}},
	}, nil)
	r.builder.hold = true
	done := runAsync(context.Background(), r.planned(t, 3, p))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	waits := map[string][]string{
		"DEV-2": {"DEV-1", "s", "conflict set"},
		"DEV-3": {"contract", "api"},
	}
	for key, words := range waits {
		waitFor(t, key+" queued with why it waits", func() bool {
			tk, err := r.store.GetTicket(context.Background(), r.runID, key)
			return err == nil && tk.State == StateQueued && containsAll(tk.Waits, words)
		})
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, key := range []string{"DEV-2", "DEV-3"} {
		if tk := r.ticket(t, key); tk.State != StateDone || tk.Waits != "" {
			t.Errorf("%s = %q waiting %q, want done in place and waiting for nothing", key, tk.State, tk.Waits)
		}
	}
}

func TestPlannedTicketWaitingOnABlockerIsQueuedSayingSo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-4"), By: []string{"DEV-9"}}}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-4", DependsOn: []string{"DEV-9"}}, {Key: "DEV-5"}}, nil)
	r.builder.hold = true
	done := runAsync(context.Background(), r.planned(t, 1, p))
	started(t, r)
	waitFor(t, "DEV-4 queued for its blocker", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-4")
		return err == nil && tk.State == StateQueued && containsAll(tk.Waits, []string{"blocker", "DEV-9"})
	})
	waitFor(t, "DEV-5 queued until it is ready", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-5")
		return err == nil && tk.State == StateQueued && tk.Waits != ""
	})
	// DEV-9, outside the run, is done: DEV-4 waited for it, and builds.
	r.tracker.mu.Lock()
	r.tracker.state["DEV-9"] = "Done"
	r.tracker.mu.Unlock()
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-4"); tk.State != StateDone {
		t.Errorf("DEV-4 = %q waiting %q, want built once its blocker was done", tk.State, tk.Waits)
	}
}

// A finished run leaves no ticket looking as if it will still build: one
// still waiting for a blocker held for a person, or never listed ready by
// the tracker (done in an earlier run, or blocked by a stalled ticket), is
// held saying why.
func TestPlannedTicketsStillWaitingAreHeldWhenTheRunEnds(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-4"), By: []string{"DEV-9"}}}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-9"}, {Key: "DEV-4", DependsOn: []string{"DEV-9"}}, {Key: "DEV-5"}}, nil)
	p.Hold("DEV-9", "a person decides its scope")
	if err := finish(t, runAsync(context.Background(), r.planned(t, 1, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := map[string]string{"DEV-4": "waits for its blocker DEV-9", "DEV-5": WaitTracker}
	for key, why := range want {
		if tk := r.ticket(t, key); tk.State != StateHeld || tk.Waits != why {
			t.Errorf("%s = %q waiting %q after the run, want held waiting %q", key, tk.State, tk.Waits, why)
		}
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %q, want done", tk.State)
	}
}

// fullUntilFreed answers no room once anything is live, until freed.
type fullUntilFreed struct {
	mu    sync.Mutex
	freed bool
}

func (f *fullUntilFreed) Check(_ context.Context, live, _ int) capacity.Verdict {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.freed || live == 0 {
		return capacity.Verdict{}
	}
	return capacity.Verdict{Check: capacity.CheckSandboxes, Reason: "1 live sandboxes, at max_sandbox 1"}
}

func (f *fullUntilFreed) free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

// The first ticket the capacity checks stop says what they found; the ones
// after it in the plan, never checked in that pass, wait for capacity too.
func TestTicketsWaitingForCapacityAreQueuedSayingSo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeS}, {Key: "DEV-2"}, {Key: "DEV-3", Size: plan.SizeL}}, nil)
	r.builder.hold = true
	c := &fullUntilFreed{}
	s := r.planned(t, 3, p)
	s.d.Capacity = c
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	want := map[string]string{"DEV-2": "waits for capacity: 1 live sandboxes, at max_sandbox 1", "DEV-3": WaitCapacity}
	for key, why := range want {
		waitFor(t, key+" queued for capacity", func() bool {
			tk, err := r.store.GetTicket(context.Background(), r.runID, key)
			return err == nil && tk.State == StateQueued && tk.Waits == why
		})
	}
	c.free()
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, key := range []string{"DEV-2", "DEV-3"} {
		if tk := r.ticket(t, key); tk.State != StateDone || tk.Waits != "" {
			t.Errorf("%s = %q waiting %q, want done and waiting for nothing", key, tk.State, tk.Waits)
		}
	}
}

func TestTicketWaitingForAFreeBuilderSaysSo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	waitFor(t, "DEV-2 queued for a builder", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-2")
		return err == nil && tk.State == StateQueued && strings.Contains(tk.Waits, "free builder")
	})
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func containsAll(s string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}
