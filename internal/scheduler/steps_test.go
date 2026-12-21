package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stepsOf are the ticket's kept steps, by name, with how each ended.
func stepsOf(t *testing.T, r *rig, key string) ([]string, []store.TicketStep) {
	t.Helper()
	steps, err := r.store.ListTicketSteps(context.Background(), store.StepFilter{RunID: r.runID, Ticket: key})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range steps {
		names = append(names, st.Step)
	}
	return names, steps
}

// afm records each step's time for every ticket it builds, on the machine
// that built it: start, stack, build, checks, review and pull
// request, each ended by the next, the last by the pull request opening.
func TestABuildRecordsEachStepOnTheConductor(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	names, steps := stepsOf(t, r, "DEV-1")
	if !slices.Equal(names, store.TicketStepNames) {
		t.Fatalf("steps = %v; want %v", names, store.TicketStepNames)
	}
	for i, st := range steps {
		if st.Machine != Conductor {
			t.Errorf("step %s built on %q; want the conductor", st.Step, st.Machine)
		}
		if st.EndedAt.IsZero() || st.EndedAt.Before(st.StartedAt) {
			t.Errorf("step %s = %v to %v; want it ended after it started", st.Step, st.StartedAt, st.EndedAt)
		}
		want := store.StepNext
		if i == len(steps)-1 {
			want = store.StepDone
		}
		if st.Outcome != want {
			t.Errorf("step %s ended %q; want %q", st.Step, st.Outcome, want)
		}
	}
}

// A build that stops ends its open step as stopped, so a stalled ticket's
// time is never counted as a finished one's.
func TestAStalledBuildEndsItsStepStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.outcomes["DEV-1"] = review.Outcome{Rounds: 3, Findings: []review.Finding{{Severity: "blocker", Summary: "it is wrong"}}}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	names, steps := stepsOf(t, r, "DEV-1")
	if len(steps) == 0 || slices.Contains(names, store.StepPR) {
		t.Fatalf("steps = %v; want the build to stop before its pull request", names)
	}
	last := steps[len(steps)-1]
	if last.Outcome != store.StepStopped || last.EndedAt.IsZero() {
		t.Errorf("last step = %+v; want it ended, stopped", last)
	}
}
