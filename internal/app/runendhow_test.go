package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How a run ends is what a proven server's release waits on: a
// stalled ticket or an afm error counts against the release; a person's
// stop or a held ticket does not.
func TestRunToEndRecordsHowTheRunEnded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		tickets          []string
		buildErr         error
		stop             bool
		finished, failed int
	}{
		{name: "every ticket done", tickets: []string{"DEV-28=done", "DEV-31=done"}, finished: 1},
		{name: "a ticket stalled", tickets: []string{"DEV-28=done", "DEV-31=stalled"}, failed: 1},
		{name: "a ticket held", tickets: []string{"DEV-28=done", "DEV-31=held"}},
		{name: "an afm error", tickets: []string{"DEV-28=done"}, buildErr: errors.New("store gone"), failed: 1},
		{name: "the weekly usage cap", tickets: []string{"DEV-28=done"}, buildErr: fmt.Errorf("stop: %w", scheduler.ErrWeeklyCap)},
		// A tracker that kept failing stops the run, which the
		// operator continues; it is no fault of the release.
		{name: "the tracker kept failing", tickets: []string{"DEV-28=done", "DEV-31=queued"},
			buildErr: fmt.Errorf("list ready tickets: %w for 15m0s: timed out", scheduler.ErrTrackerDown)},
		{name: "stopped by a person", tickets: []string{"DEV-28=done"}, buildErr: context.Canceled, stop: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, r := endingRun(t)
			savePlan(t, st, r)
			withTickets(t, st, r, tt.tickets...)
			if err := st.TakeRelease(context.Background(), "v0.1.114"); err != nil {
				t.Fatal(err)
			}
			endWith(st, r.ID, tt.buildErr, tt.stop)
			got, err := st.ReleaseTrial(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got.Finished != tt.finished || got.Failed != tt.failed {
				t.Errorf("trial = %+v, want %d finished and %d failed", got, tt.finished, tt.failed)
			}
			run, err := st.GetRun(context.Background(), r.ID)
			if err != nil || run.State == store.RunRunning {
				t.Errorf("run = %+v, %v; want it ended", run, err)
			}
		})
	}
}

// endWith runs run runID to its end with a build returning buildErr, the
// run's context cancelled first when stop says a person stopped it.
func endWith(st *store.Store, runID int64, buildErr error, stop bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	build := func(context.Context) error {
		if stop {
			cancel()
		}
		return buildErr
	}
	_ = runToEnd(ctx, st, runID, build, &fakeReclaimer{}, time.Hour, slog.New(slog.DiscardHandler))
}
