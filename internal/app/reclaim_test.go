package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// endingRun is a store with a running run, and another running run that
// builds DEV-2 in the same worktrees.
func endingRun(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateRun(ctx, store.Run{Epic: "Q", StartedBy: "n", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: other.ID, Key: "DEV-2", State: "building"}); err != nil {
		t.Fatal(err)
	}
	return st, r
}

func TestRunToEndReclaimsStalledSandboxes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		buildErr  error
		wantState string
	}{
		{name: "finished", wantState: store.RunFinished},
		{name: "stopped", buildErr: errors.New("usage cap"), wantState: store.RunStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, r := endingRun(t)
			gc := &fakeReclaimer{keys: []string{"DEV-1", "DEV-2"}}
			keep := 7 * 24 * time.Hour
			// The run's own context is done by the time it ends.
			ctx, cancel := context.WithCancel(context.Background())
			build := func(context.Context) error { cancel(); return tt.buildErr }

			if err := runToEnd(ctx, st, r.ID, build, gc, keep, slog.New(slog.DiscardHandler)); !errors.Is(err, tt.buildErr) {
				t.Fatalf("runToEnd = %v, want %v", err, tt.buildErr)
			}
			if !gc.removed || gc.got.Keep != keep {
				t.Fatalf("Reclaim called %v with keep %s, want called with %s", gc.removed, gc.got.Keep, keep)
			}
			if !gc.building["DEV-2"] {
				t.Errorf("building = %v, want the other run's DEV-2 kept", gc.building)
			}
			if got, err := st.GetRun(context.Background(), r.ID); err != nil || got.State != tt.wantState {
				t.Errorf("run state = %q, %v; want %s", got.State, err, tt.wantState)
			}
		})
	}
}

func TestRunToEndLogsAFailedReclaim(t *testing.T) {
	t.Parallel()
	st, r := endingRun(t)
	var logs strings.Builder
	gc := &fakeReclaimer{err: errors.New("worktree busy")}
	err := runToEnd(context.Background(), st, r.ID, func(context.Context) error { return nil }, gc, time.Hour, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("runToEnd = %v, want a failed cleanup only logged", err)
	}
	if !strings.Contains(logs.String(), "worktree busy") {
		t.Errorf("log = %q, want the reclaim error", logs.String())
	}
}
