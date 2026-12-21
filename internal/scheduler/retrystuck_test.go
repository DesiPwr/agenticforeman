package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A person resumed a ticket whose stall the architect
// was still deciding. The run listed it again and queued it for a builder
// (slot_waiting). The architect then chose a retry, which started a build
// past the queue: it moved the ticket to In Progress but left it in the
// queue and unseen. The retry's build ended without a builder, and the next
// listing dropped it from the queue (slot_taken with no role) and held it
// as stuck In Progress "where afm moved it", hiding why it really stopped.
func TestARetryStartedWhileAResumedTicketWaitsForABuilderIsNotHeldAsStuck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.sandboxes.createErr = errors.New("worktree busy")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	l := resumedWhileItsStallIsDecided(t, r, s)

	// The architect's retry takes the free builder.
	st := &stalled{t: readyTicket("DEV-1"), attempt: 1, cause: errors.New("checks failed"), kept: "worktree w"}
	s.stallRuled(ctx, l, st, ruled{ruled: plan.Ruling{Decision: plan.StallRetry, Reason: "try again"}})
	s.launchRetries(ctx, l)
	s.collect(ctx, l, <-l.results)
	if got := r.tracker.stateOf("DEV-1"); got != "In Progress" {
		t.Fatalf("DEV-1 is %q in the tracker after its retry ended, want In Progress, where afm moved it", got)
	}
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}

	tk := r.ticket(t, "DEV-1")
	if strings.Contains(tk.Waits, "stuck") {
		t.Fatalf("DEV-1 = %s waiting %q, want its retry's own failure, not stuck", tk.State, tk.Waits)
	}
	if tk.State != StateStalled {
		t.Errorf("DEV-1 = %s, want stalled by its failed retry", tk.State)
	}
	evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-1", StallEventKinds...)
	if err != nil || len(evs) == 0 || evs[len(evs)-1].Kind != EventStalled || !strings.Contains(evs[len(evs)-1].Body, "worktree busy") {
		t.Errorf("DEV-1's stall events = %v, %v; want the failed retry's stall last", evs, err)
	}
	slots, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-1", SlotEventKinds...)
	if err != nil || len(slots) == 0 {
		t.Fatalf("DEV-1's slot events = %v, %v", slots, err)
	}
	var b scaleBody
	if last := slots[len(slots)-1]; last.Kind != EventSlotTaken || json.Unmarshal([]byte(last.Body), &b) != nil || b.Role != RoleBuilder {
		t.Errorf("DEV-1's last slot event = %s %s, want the builder taken by its retry", last.Kind, last.Body)
	}
}

// resumedWhileItsStallIsDecided plays the run up to the retry: DEV-1 was
// built in this start and stalled, the architect took its stall to decide,
// a person resumed it meanwhile, and the run queued it for a builder.
func resumedWhileItsStallIsDecided(t *testing.T, r *rig, s *Scheduler) *loop {
	t.Helper()
	ctx := context.Background()
	l := newLoop()
	l.seen["DEV-1"] = true
	s.save(ctx, store.Ticket{Key: "DEV-1", State: StateStalled, Attempts: 1})
	r.tracker.state["DEV-1"] = "In Progress"
	if err := s.resumeByDecision(ctx, "DEV-1", store.Resume{TicketKey: "DEV-1", By: "Naresh", Reason: "a person resumed it"}); err != nil {
		t.Fatal(err)
	}
	s.reopenResumed(ctx, l)
	if l.seen["DEV-1"] {
		t.Fatal("the resumed DEV-1 was not listed again")
	}
	s.queue(ctx, l, map[string]bool{"DEV-1": true})
	return l
}

// A ticket afm moved in progress in this start and listed again with
// nothing building it, as one whose build failed for afm's own fault and
// whose move back to ready failed, goes back to the ready status and the
// queue; when that move fails again, the hold says so rather than calling
// it stuck where afm moved it.
func TestATicketAfmMovedInProgressWithNothingBuildingItGoesBackToTheQueue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		moveErr  error
		state    string
		waits    []string
		inStatus string
	}{
		{"moved back", nil, StateQueued, []string{WaitMovedBack}, "Todo"},
		{"move back fails", errors.New("linear is down"), StateHeld, []string{"moving it back to Todo failed", "linear is down"}, "In Progress"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			s, l := afmHoldListedAgainInProgress(t, r)
			r.tracker.setMoveErr(tc.moveErr)
			if err := s.launchReady(ctx, l); err != nil {
				t.Fatalf("launchReady: %v", err)
			}
			tk := r.ticket(t, "DEV-1")
			if tk.State != tc.state || !containsAll(tk.Waits, tc.waits) {
				t.Errorf("DEV-1 = %s waiting %q, want %s waiting %q", tk.State, tk.Waits, tc.state, tc.waits)
			}
			if strings.Contains(tk.Waits, "nothing is building it") {
				t.Errorf("DEV-1 waits %q, want it not called stuck where afm moved it", tk.Waits)
			}
			if got := r.tracker.stateOf("DEV-1"); got != tc.inStatus {
				t.Errorf("DEV-1 is %q in the tracker, want %q", got, tc.inStatus)
			}
		})
	}
}

// afmHoldListedAgainInProgress builds DEV-1 in this start, its worktree
// failing, holds it for that, afm's own fault, and lets the run build it
// again while the tracker refuses to move it back to ready: it is left In
// Progress, unseen, for the next listing.
func afmHoldListedAgainInProgress(t *testing.T, r *rig) (*Scheduler, *loop) {
	t.Helper()
	ctx := context.Background()
	r.sandboxes.createErr = errors.New("worktree busy")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	s.collect(ctx, l, <-l.results)
	s.save(ctx, store.Ticket{Key: "DEV-1", State: StateHeld, Attempts: 1})
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "create sandbox: worktree busy", Kind: HoldWorktree, Attempt: 1})
	r.tracker.setMoveErr(errors.New("linear is down"))
	s.requeueHeld(ctx, l)
	if l.seen["DEV-1"] || r.tracker.stateOf("DEV-1") != "In Progress" {
		t.Fatalf("DEV-1 seen %v, %q in the tracker; want it listed again, left In Progress", l.seen["DEV-1"], r.tracker.stateOf("DEV-1"))
	}
	return s, l
}

// A ticket afm moved in progress in this start, listed ready again since,
// and then moved in progress by a person with nothing building it is still
// held as stuck: the move is the person's, not afm's to undo.
func TestATicketAPersonMovedInProgressAfterAfmIsStillHeldAsStuck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	// DEV-1 waits for a red base's fix, not its turn in the queue, which
	// is never stuck.
	why := "waits for the fix BILL-1: main of o/r is red, and its fix builds first"
	s.d.Repairs = &fakeRepairs{fix: "BILL-1", why: why}
	planned(s, "DEV-1")
	l := newLoop()
	l.movesInProgress("DEV-1")
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.Waits != why {
		t.Fatalf("DEV-1 waits %q, want %q", tk.Waits, why)
	}
	r.tracker.setInProgress("DEV-1")
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateHeld || !strings.Contains(tk.Waits, "nothing is building it") {
		t.Errorf("DEV-1 = %s waiting %q, want held as stuck", tk.State, tk.Waits)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "In Progress" {
		t.Errorf("DEV-1 is %q in the tracker, want it left where the person moved it", got)
	}
}

func (f *fakeTracker) setMoveErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moveErr = err
}

// setInProgress moves key to the in-progress status, as a person or a tool
// outside afm would.
func (f *fakeTracker) setInProgress(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[key] = "In Progress"
}
