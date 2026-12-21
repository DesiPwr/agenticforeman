package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A person resumed a ticket in a continued run whose builders were all
// in use. The run listed it again and queued it for a builder; later, with the tracker showing it In Progress and
// no builder holding it, the run held it as stuck "where afm moved it". It
// was waiting its turn. A ticket queued for a builder is never stuck: it
// keeps its place, goes back to the ready status, and builds when a
// builder frees.
func TestAResumedTicketWaitingForABuilderIsNotHeldAsStuck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	l := newLoop()
	// DEV-2 holds the one builder; DEV-1 was held earlier in the run.
	l.seen["DEV-2"], l.inflight["DEV-2"] = true, true
	l.seen["DEV-1"] = true
	s.save(ctx, store.Ticket{Key: "DEV-1", State: StateHeld, Attempts: 1})
	r.tracker.setInProgress("DEV-1")
	if err := s.resumeByDecision(ctx, "DEV-1", store.Resume{TicketKey: "DEV-1", By: "Naresh", Reason: "a person resumed it"}); err != nil {
		t.Fatal(err)
	}
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued || tk.Waits != WaitBuilder {
		t.Fatalf("DEV-1 = %s waiting %q, want queued waiting %q", tk.State, tk.Waits, WaitBuilder)
	}

	// While it waits, the tracker shows it In Progress with nothing
	// building it, and the run reads the tracker again: the stuck check.
	r.tracker.setInProgress("DEV-1")
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateQueued || tk.Waits != WaitBuilder || strings.Contains(tk.Waits, "stuck") {
		t.Fatalf("DEV-1 = %s waiting %q, want still queued waiting %q, not stuck", tk.State, tk.Waits, WaitBuilder)
	}
	if l.stuck["DEV-1"] != "" {
		t.Fatalf("DEV-1 is listed stuck: %q", l.stuck["DEV-1"])
	}
	if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
		t.Errorf("DEV-1 is %q in the tracker, want Todo, so it builds when a builder frees", got)
	}

	// DEV-2's build ends, freeing the builder: DEV-1 builds.
	delete(l.inflight, "DEV-2")
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	if !l.inflight["DEV-1"] {
		t.Fatalf("DEV-1 is not building once the builder freed; it is %s waiting %q", r.ticket(t, "DEV-1").State, r.ticket(t, "DEV-1").Waits)
	}
	s.collect(ctx, l, <-l.results)
}

// A ticket waiting for the builder it already has running, found In
// Progress, is neither stuck nor moved back to ready: that builder, maybe
// another run's, is building it, and moving it would undo that builder's
// move.
func TestATicketWaitingForItsRunningBuilderIsLeftInProgress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	l.waits["DEV-1"] = WaitBuilderRunning
	s.save(ctx, store.Ticket{Key: "DEV-1", State: StateQueued, Waits: WaitBuilderRunning})
	r.tracker.setInProgress("DEV-1")
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateQueued || tk.Waits != WaitBuilderRunning {
		t.Errorf("DEV-1 = %s waiting %q, want queued waiting %q", tk.State, tk.Waits, WaitBuilderRunning)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "In Progress" {
		t.Errorf("DEV-1 is %q in the tracker, want In Progress, where its running builder put it", got)
	}
}

// stuckWhy never calls stuck a ticket that waits its turn in the queue,
// for a builder, for its own running builder to end or for capacity, nor
// one waiting for the tracker; one with no such wait, or another, is.
func TestStuckWhySkipsEveryQueuedWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		waits string
		stuck bool
	}{
		{WaitBuilder, false},
		{WaitBuilderRunning, false},
		{WaitCapacity, false},
		{"waits for capacity: weekly usage is at 92%", false},
		{WaitTracker, false},
		{"", true},
		{"waits for its blocker DEV-2", true},
	}
	for _, tc := range tests {
		t.Run(tc.waits, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, "DEV-7")
			s := r.scheduler(t, 1)
			r.tracker.setInProgress("DEV-7")
			l := newLoop()
			if tc.waits != "" {
				l.waits["DEV-7"] = tc.waits
			}
			if _, stuck := s.stuckWhy(context.Background(), l, "DEV-7"); stuck != tc.stuck {
				t.Errorf("stuckWhy with waits %q = stuck %v, want %v", tc.waits, stuck, tc.stuck)
			}
		})
	}
}
