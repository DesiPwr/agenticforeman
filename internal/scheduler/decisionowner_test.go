package scheduler

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A decision was raised by one run for a ticket, and another run, building
// only a different ticket in the same repo, applied it, listed
// that ticket resumed and ended counting it. A decision is applied by the run
// that raised it while that run runs; another run leaves it alone.
func TestARunLeavesADecisionAnotherRunningRunRaised(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	raiser, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: raiser.ID, Key: "DEV-138", State: StateHeld}); err != nil {
		t.Fatal(err)
	}
	d := fileHold(t, &rig{store: r.store, runID: raiser.ID})
	answer(t, r, d.ID)

	s := r.brokered(t, 1, run44Architect())
	s.d.Tracker = newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138})
	s.d.Decisions = r.store
	// DEV-1 builds for a while, so the run polls with the
	// answer waiting.
	r.builder.hold = true
	done := runAsync(ctx, s)
	<-r.builder.startedCh
	passes(t, r, 10)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	got, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil || !got.AppliedAt.IsZero() {
		t.Errorf("decision = %+v, %v; want it left for run %d, which raised it", got, err, raiser.ID)
	}
	// The run's status and its end both read its tickets.
	tickets, err := r.store.ListTickets(ctx, r.runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		if tk.Key != "DEV-1" {
			t.Errorf("run %d lists %s (%s), want only its own ticket DEV-1", r.runID, tk.Key, tk.State)
		}
	}
	for _, key := range []string{"DEV-137", "DEV-138"} {
		if steps := r.applySteps(t, key); len(steps) != 0 {
			t.Errorf("run %d recorded steps on %s: %+v, want none", r.runID, key, steps)
		}
	}
}
