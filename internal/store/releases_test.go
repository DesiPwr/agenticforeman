package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReleaseTrialCountsRunsEndedSinceTheReleaseWasTaken(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	clock := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return clock }
	if _, err := st.ReleaseTrial(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReleaseTrial before any release = %v, want ErrNotFound", err)
	}
	run := func(how string) {
		t.Helper()
		r, err := st.CreateRun(ctx, Run{Epic: "E", StartedBy: "test", State: RunRunning})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.EndRun(ctx, r.ID, RunStopped, how); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.TakeRelease(ctx, "v0.1.108"); err != nil {
		t.Fatal(err)
	}
	run(RunEndStalled) // under the old release: not counted for the new one
	clock = clock.Add(time.Hour)
	if err := st.TakeRelease(ctx, "v0.1.114"); err != nil {
		t.Fatal(err)
	}
	taken := clock
	clock = clock.Add(time.Hour)
	run(RunEndFinished)
	run(RunEndStopped) // stopped by a person, or held: not a failure
	run(RunEndError)
	run(RunEndStalled)
	// A restart on the same release keeps the time it was first taken.
	clock = clock.Add(time.Hour)
	if err := st.TakeRelease(ctx, "v0.1.114"); err != nil {
		t.Fatal(err)
	}
	got, err := st.ReleaseTrial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := ReleaseTrial{Version: "v0.1.114", Since: taken, Finished: 1, Failed: 2}
	if got != want {
		t.Errorf("ReleaseTrial = %+v, want %+v", got, want)
	}
}

func TestEndRunRecordsWhenAndHow(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	r, err := st.CreateRun(ctx, Run{Epic: "E", StartedBy: "test", State: RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EndRun(ctx, r.ID, RunFinished, RunEndFinished); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetRun(ctx, r.ID)
	if err != nil || got.State != RunFinished {
		t.Errorf("run = %+v, %v; want finished", got, err)
	}
	if err := st.EndRun(ctx, r.ID+99, RunFinished, RunEndFinished); !errors.Is(err, ErrNotFound) {
		t.Errorf("EndRun of a missing run = %v, want ErrNotFound", err)
	}
}
