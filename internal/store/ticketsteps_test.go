package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A ticket's steps are kept one after another: beginning a step ends the
// one open before it, the repo defaults to the run's, and ending the
// ticket's steps closes the open one with its outcome.
func TestTicketStepsFollowOneAnother(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, err := s.CreateRun(ctx, Run{Epic: "DEV-1", Repo: "acme/widgets", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	clock := fixedNow
	s.now = func() time.Time { return clock }
	for _, step := range []string{StepStart, StepStack, StepBuild} {
		if _, err := s.BeginTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-2", Machine: "conductor", Step: step}); err != nil {
			t.Fatalf("BeginTicketStep(%s): %v", step, err)
		}
		clock = clock.Add(time.Minute)
	}
	// Beginning the step that is open already changes nothing.
	if _, err := s.BeginTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-2", Machine: "conductor", Step: StepBuild}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTicketSteps(ctx, run.ID, "DEV-2", StepDone); err != nil {
		t.Fatalf("EndTicketSteps: %v", err)
	}
	got, err := s.ListTicketSteps(ctx, StepFilter{Ticket: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	checkMinuteSteps(t, got)
	// With nothing open, ending is not a miss: a build may end before its
	// first step.
	if err := s.EndTicketSteps(ctx, run.ID, "DEV-2", StepStopped); err != nil {
		t.Errorf("EndTicketSteps with none open: %v", err)
	}
}

// Steps list in the order they started even when a later start's stamp is
// shorter text: RFC3339Nano drops trailing zeros, so "05Z" sorts after
// "05.5Z" as text though it is earlier (a flaky step order).
func TestTicketStepsListInTimeOrderWhateverTheirStampLength(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, err := s.CreateRun(ctx, Run{Epic: "DEV-1", Repo: "acme/widgets", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	clock := fixedNow.Truncate(time.Second)
	s.now = func() time.Time { return clock }
	offsets := []time.Duration{0, 500 * time.Millisecond, 600 * time.Millisecond, 650 * time.Millisecond}
	steps := []string{StepStart, StepStack, StepBuild, StepChecks}
	for i, step := range steps {
		clock = fixedNow.Truncate(time.Second).Add(offsets[i])
		if _, err := s.BeginTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-2", Machine: "conductor", Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	// A worker's step reported late, started before the ones kept so far.
	if _, err := s.AddTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-2", Machine: "box", Step: StepStart,
		StartedAt: fixedNow.Truncate(time.Second).Add(-100 * time.Millisecond), EndedAt: clock, Outcome: StepNext}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListTicketSteps(ctx, StepFilter{Ticket: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range got {
		names = append(names, st.Machine+":"+st.Step)
	}
	want := []string{"box:start", "conductor:start", "conductor:stack", "conductor:build", "conductor:checks"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("steps = %v; want %v", names, want)
	}
}

// checkMinuteSteps wants three steps of the run's repo on the conductor, a
// minute each from fixedNow, the first going on to the next and the last done.
func checkMinuteSteps(t *testing.T, got []TicketStep) {
	t.Helper()
	if len(got) != 3 {
		t.Fatalf("steps = %+v, want 3", got)
	}
	for i, st := range got {
		if st.Repo != "acme/widgets" || st.Machine != "conductor" {
			t.Errorf("step %d = %+v, want the run's repo on the conductor", i, st)
		}
		if want := fixedNow.Add(time.Duration(i) * time.Minute); !st.StartedAt.Equal(want) {
			t.Errorf("step %s started %v, want %v", st.Step, st.StartedAt, want)
		}
		if want := fixedNow.Add(time.Duration(i+1) * time.Minute); !st.EndedAt.Equal(want) {
			t.Errorf("step %s ended %v, want %v", st.Step, st.EndedAt, want)
		}
	}
	if got[0].Outcome != StepNext || got[2].Outcome != StepDone {
		t.Errorf("outcomes = %q, %q; want %q then %q", got[0].Outcome, got[2].Outcome, StepNext, StepDone)
	}
}

// Steps kept with their own times (a worker's report, or a seed) are kept
// as given, and the list filters by machine and run.
func TestTicketStepsKeptAsGivenAndFiltered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, err := s.CreateRun(ctx, Run{Epic: "DEV-1", Repo: "acme/widgets", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	at := fixedNow.Add(-time.Hour)
	kept, err := s.AddTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-3", Repo: "acme/gizmos", Machine: "box", Step: StepBuild,
		StartedAt: at, EndedAt: at.Add(5 * time.Minute), Outcome: StepNext})
	if err != nil {
		t.Fatalf("AddTicketStep: %v", err)
	}
	if kept.ID == 0 || kept.Repo != "acme/gizmos" {
		t.Errorf("kept = %+v", kept)
	}
	if _, err := s.BeginTicketStep(ctx, TicketStep{RunID: run.ID, Ticket: "DEV-4", Machine: "conductor", Step: StepStart}); err != nil {
		t.Fatal(err)
	}
	box, err := s.ListTicketSteps(ctx, StepFilter{Machine: "box"})
	if err != nil {
		t.Fatal(err)
	}
	if len(box) != 1 || box[0].Ticket != "DEV-3" || !box[0].EndedAt.Equal(at.Add(5*time.Minute)) {
		t.Errorf("box's steps = %+v", box)
	}
	all, err := s.ListTicketSteps(ctx, StepFilter{RunID: run.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Errorf("the run's steps = %+v, want 2", all)
	}
}

// A step without a ticket, a machine or a known name is refused, and a step
// in no run is a miss.
func TestTicketStepsRefuseBadSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, err := s.CreateRun(ctx, Run{Epic: "DEV-1", Repo: "acme/widgets", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []TicketStep{
		{RunID: run.ID, Ticket: "", Machine: "box", Step: StepBuild},
		{RunID: run.ID, Ticket: "DEV-5", Machine: "", Step: StepBuild},
		{RunID: run.ID, Ticket: "DEV-5", Machine: "box", Step: "lunch"},
	} {
		if _, err := s.BeginTicketStep(ctx, bad); err == nil {
			t.Errorf("BeginTicketStep(%+v) kept it", bad)
		}
		if _, err := s.AddTicketStep(ctx, bad); err == nil {
			t.Errorf("AddTicketStep(%+v) kept it", bad)
		}
	}
	if _, err := s.BeginTicketStep(ctx, TicketStep{RunID: 999, Ticket: "DEV-5", Machine: "box", Step: StepBuild}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a step in no run = %v, want ErrNotFound", err)
	}
}
