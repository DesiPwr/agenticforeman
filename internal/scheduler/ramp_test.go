package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// A run starts with one builder; while ready tickets wait, each scaler tick
// adds one more, and each waiting ticket says so in its state and events.
func TestRunStartsWithOneBuilderAndAddsOnePerTick(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.builder.hold = true
	p := DefaultPools()
	p.MaxAgents = 10
	s := r.schedulerWith(t, p)
	ticks := make(chan time.Time)
	s.scaleTicks = ticks
	done := runAsync(context.Background(), s)

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	waitFor(t, "DEV-2 and DEV-3 queued", func() bool {
		return r.ticketState("DEV-2") == StateQueued && r.ticketState("DEV-3") == StateQueued
	})
	if got := r.slotState(t, "DEV-2"); got != RoleBuilder {
		t.Errorf("DEV-2 waits for %q, want builder", got)
	}
	noMoreStarts(t, r)

	ticks <- time.Now()
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2", got)
	}
	noMoreStarts(t, r)
	if got := r.slotState(t, "DEV-2"); got != "" {
		t.Errorf("DEV-2 still waits for %q once building", got)
	}
	ticks <- time.Now()
	if got := started(t, r); got != "DEV-3" {
		t.Fatalf("third build = %s, want DEV-3", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, RoleBuilder, EventScaleAdded)
	if err != nil || len(evs) != 2 {
		t.Errorf("builder scale_added events = %d (%v), want 2", len(evs), err)
	}
}

// A CI fix round needs a builder like any build: while the only one is busy
// it waits, and asks the scaler for another, rather than run over the pool.
func TestACIFixRoundWaitsForAFreeBuilder(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, pendingOn("h1"))
	ticks := make(chan time.Time)
	s.scaleTicks = ticks
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	waitFor(t, "DEV-1's pull request", func() bool { return r.ticketState("DEV-1") == StateReview })

	r.builder.mu.Lock()
	r.builder.hold = true
	r.builder.mu.Unlock()
	r.tracker.add(readyTicket("DEV-2"))
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s", got)
	}
	setCI := func(st github.CIStatus) {
		ci.mu.Lock()
		defer ci.mu.Unlock()
		ci.statuses = []github.CIStatus{st}
	}
	// CI fails on every read until the fix round runs, then passes on its push.
	setCI(failedOn("h1", 7, "a_test.go:12: want 1", "a_test.go"))
	r.builder.mu.Lock()
	r.builder.onResume = func(string) { setCI(passedOn("h2")) }
	r.builder.mu.Unlock()
	waitFor(t, "DEV-1's CI to fail", func() bool { return slices.Contains(r.ciKinds(t), EventCIFailed) })
	passes(t, r, 3)
	if got := r.resumes(); len(got) != 0 {
		t.Fatalf("a fix round ran while the one builder was busy: %q", got)
	}
	// The pool is at its maximum of one, so the ask shows as a hold.
	ticks <- time.Now()
	waitFor(t, "the scaler to say the builder pool is full", func() bool {
		evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, RoleBuilder, EventScaleHeld)
		return err == nil && len(evs) == 1
	})

	close(r.builder.release)
	waitFor(t, "the fix round once DEV-2 is done", func() bool { return len(r.resumes()) == 1 })
	waitFor(t, "both pull requests", func() bool {
		return r.ticketState("DEV-1") == StateReview && r.ticketState("DEV-2") == StateReview
	})
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The review gate gets the run's QA and reviewer slots.
func TestBuildsReviewWithTheRunsSlots(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.gate.inputs) != 1 || r.gate.inputs[0].Slots == nil {
		t.Fatalf("gate inputs = %+v, want one with the run's slots", r.gate.inputs)
	}
}

func noMoreStarts(t *testing.T, r *rig) {
	t.Helper()
	passes(t, r, 3)
	if n := len(r.builder.startedCh); n != 0 {
		t.Fatalf("%d builders started with no scaler tick", n)
	}
}

func (r *rig) ticketState(key string) string {
	tk, err := r.store.GetTicket(context.Background(), r.runID, key)
	if err != nil {
		return ""
	}
	return tk.State
}

func (r *rig) slotState(t *testing.T, key string) string {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, SlotEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return SlotState(evs)
}
