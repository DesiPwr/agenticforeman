package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket stalled, a person resumed it, and then the
// architect's decision on the stall held it. After the server restarted the
// ticket was queued, not held: the resume, recorded before the hold and
// never taken by a build, won. On a restart a ticket follows its latest
// hold or resume, in the order they were recorded, by either path: a stall
// the architect held, or afm hold.
func TestARestartFollowsTheLatestHoldOrResume(t *testing.T) {
	t.Parallel()
	const person, decision = "naresh", reasonHeldForDecision + "7"
	for _, tc := range []struct {
		name  string
		steps []func(t *testing.T, r *rig)
		held  bool
	}{
		{"stall held, then resumed", []func(*testing.T, *rig){stalledStep, stallHeldStep, resumeStep(person)}, false},
		{"stall held, then resumed by a decision", []func(*testing.T, *rig){stalledStep, stallHeldStep, resumeStep(decision)}, false},
		{"stalled, resumed, then the stall held", []func(*testing.T, *rig){stalledStep, resumeStep(person), stallHeldStep}, true},
		{"stalled, resumed by a decision, then the stall held", []func(*testing.T, *rig){stalledStep, resumeStep(decision), stallHeldStep}, true},
		{"afm hold, then resumed", []func(*testing.T, *rig){afmHoldStep, resumeStep(person)}, false},
		{"afm hold, resumed, then afm hold", []func(*testing.T, *rig){afmHoldStep, resumeStep(person), afmHoldStep}, true},
		{"afm hold, resumed by a decision, then afm hold", []func(*testing.T, *rig){afmHoldStep, resumeStep(decision), afmHoldStep}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, "DEV-2")
			r.builder.hold = true
			defer close(r.builder.release)
			for _, step := range tc.steps {
				step(t, r)
			}
			restartsOn(t, r, tc.held)
		})
	}
}

// restartsOn starts the run again and checks DEV-2 is held, or built.
func restartsOn(t *testing.T, r *rig, held bool) {
	t.Helper()
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	if !held {
		waitFor(t, "DEV-2 built again after its resume", func() bool { return builderTook(r, "DEV-2") })
		cancel()
		_ = finish(t, done)
		return
	}
	// A run whose only ticket is held for a person ends; one that builds
	// it waits on its held builder, and is stopped here.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cancel()
		_ = finish(t, done)
	}
	if tk := r.ticket(t, "DEV-2"); tk.State != StateHeld || builderTook(r, "DEV-2") {
		t.Errorf("DEV-2 = %q waiting %q after the restart, built %v; want held: its hold came after the resume",
			tk.State, tk.Waits, builderTook(r, "DEV-2"))
	}
}

// stalledStep records DEV-2's stall, put to the architect.
func stalledStep(t *testing.T, r *rig) {
	t.Helper()
	b := stallBody{Reason: "builder reported blocked: the store has no query for it", Attempt: 1, Kind: HoldBuilder}
	r.stallEvent(t, "DEV-2", EventStalled, b)
	r.stallEvent(t, "DEV-2", EventStallAsked, b)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateStalled, Branch: "afm/dev-2", Attempts: 1}, "")
	r.tracker.state["DEV-2"] = "In Progress"
}

// stallHeldStep records the architect holding DEV-2's stall for a person,
// as holdStall does: the tracker is left where it was.
func stallHeldStep(t *testing.T, r *rig) {
	t.Helper()
	b := stallBody{Reason: "builder reported blocked: the store has no query for it", Attempt: 1, Kind: HoldBuilder, Decision: "needs a person"}
	r.stallEvent(t, "DEV-2", EventStallHeld, b)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateHeld, Branch: "afm/dev-2", Attempts: 1}, "")
}

// afmHoldStep records an afm hold of DEV-2 carried out, as takeHold does.
func afmHoldStep(t *testing.T, r *rig) {
	t.Helper()
	askHold(t, r, "DEV-2", "wait for the schema")
	asked := lastEventID(t, r)
	h := HoldAsked{By: "naresh", Reason: "wait for the schema", Asked: asked}
	s := r.scheduler(t, 1)
	s.heldEvent(context.Background(), "DEV-2", h)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateHeld, Waits: OperatorHeldWaits(h.By, h.Reason), Branch: "afm/dev-2", Attempts: 1}, "")
}

// resumeStep resumes DEV-2 with reason, as afm resume and a decision do.
func resumeStep(reason string) func(*testing.T, *rig) {
	return func(t *testing.T, r *rig) {
		t.Helper()
		held := r.ticket(t, "DEV-2")
		if _, err := ResumeTicket(context.Background(), r.tracker, r.store, "Todo", true, held,
			store.Resume{RunID: r.runID, TicketKey: "DEV-2", By: "naresh", Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
}
