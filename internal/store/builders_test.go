package store

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
)

func TestTakeBuilderRefusesASecondWhileOneRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID

	first, err := s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run, Session: "s-1", Dir: "/w/dev-1"})
	if err != nil {
		t.Fatalf("TakeBuilder: %v", err)
	}
	if first.Holder == "" {
		t.Fatal("TakeBuilder gave no holder token")
	}
	_, err = s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run, Session: "s-2", Dir: "/w/dev-1"})
	var held *BuilderHeldError
	if !errors.As(err, &held) || !errors.Is(err, ErrBuilderRunning) {
		t.Fatalf("second TakeBuilder = %v, want a BuilderHeldError wrapping ErrBuilderRunning", err)
	}
	if held.Running.Session != "s-1" || held.Running.Holder != first.Holder {
		t.Errorf("refusal names %+v, want the first builder's session s-1", held.Running)
	}
	// Another ticket is not held up.
	if _, err := s.TakeBuilder(ctx, Builder{TicketKey: "DEV-2", RunID: run}); err != nil {
		t.Errorf("TakeBuilder for another ticket: %v", err)
	}
}

func TestTakeBuilderLetsOneOfManyConcurrentStartsThrough(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run})
		})
	}
	wg.Wait()
	took, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			took++
		case errors.Is(err, ErrBuilderRunning):
			refused++
		default:
			t.Errorf("TakeBuilder: %v", err)
		}
	}
	if took != 1 || refused != n-1 {
		t.Errorf("%d took the builder and %d were refused, want 1 and %d", took, refused, n-1)
	}
}

func TestReleaseBuilderFreesOnlyItsOwnHolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID

	b, err := s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run})
	if err != nil {
		t.Fatalf("TakeBuilder: %v", err)
	}
	if err := s.ReleaseBuilder(ctx, "DEV-1", "someone-else"); err != nil {
		t.Fatalf("ReleaseBuilder by another holder: %v", err)
	}
	if _, err := s.GetBuilder(ctx, "DEV-1"); err != nil {
		t.Fatalf("GetBuilder after another holder's release: %v, want it still held", err)
	}
	if err := s.ReleaseBuilder(ctx, "DEV-1", b.Holder); err != nil {
		t.Fatalf("ReleaseBuilder: %v", err)
	}
	if _, err := s.GetBuilder(ctx, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetBuilder after release = %v, want ErrNotFound", err)
	}
	if _, err := s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run}); err != nil {
		t.Errorf("TakeBuilder after release: %v", err)
	}
}

func TestUpdateBuilderRecordsItsSessionAndProcess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID

	b, err := s.TakeBuilder(ctx, Builder{TicketKey: "DEV-1", RunID: run, Dir: "/w/dev-1"})
	if err != nil {
		t.Fatalf("TakeBuilder: %v", err)
	}
	if err := s.UpdateBuilder(ctx, "DEV-1", b.Holder, "", 4242); err != nil {
		t.Fatalf("UpdateBuilder pid: %v", err)
	}
	if err := s.UpdateBuilder(ctx, "DEV-1", b.Holder, "s-9", 0); err != nil {
		t.Fatalf("UpdateBuilder session: %v", err)
	}
	// Another holder's update changes nothing.
	if err := s.UpdateBuilder(ctx, "DEV-1", "someone-else", "s-x", 1); err != nil {
		t.Fatalf("UpdateBuilder by another holder: %v", err)
	}
	got, err := s.GetBuilder(ctx, "DEV-1")
	if err != nil {
		t.Fatalf("GetBuilder: %v", err)
	}
	want := Builder{TicketKey: "DEV-1", Holder: b.Holder, RunID: run, Session: "s-9", Dir: "/w/dev-1", PID: 4242,
		Conductor: os.Getpid(), StartedAt: fixedNow}
	if got != want {
		t.Errorf("GetBuilder = %+v, want %+v", got, want)
	}
	all, err := s.ListBuilders(ctx)
	if err != nil {
		t.Fatalf("ListBuilders: %v", err)
	}
	if len(all) != 1 || all[0] != want {
		t.Errorf("ListBuilders = %+v, want [%+v]", all, want)
	}
}
