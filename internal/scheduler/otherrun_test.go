package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// otherRun records a running run in another repo building key, and returns
// it.
func otherRun(t *testing.T, r *rig, key, state string) store.Run {
	t.Helper()
	ctx := context.Background()
	run, err := r.store.CreateRun(ctx, store.Run{Epic: "XY", StartedBy: "test", State: store.RunRunning, Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: key, State: state}); err != nil {
		t.Fatal(err)
	}
	return run
}

// A run whose only ticket waits on a blocker another
// run builds stays open, says which run, and starts the ticket once the
// blocker merges there.
func TestARunWaitsForABlockerMergingInAnotherRun(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tracker.block(readyTicket("DEV-1"), "XY-9")
	other := otherRun(t, r, "XY-9", StateBuilding)
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	done := runAsync(context.Background(), s)
	want := fmt.Sprintf("waits for XY-9 (run %d) to merge", other.ID)
	waitForTicket(t, r, "DEV-1", StateQueued, want)
	stillRunning(t, r, done, 5)

	if err := r.store.SaveTicket(context.Background(), store.Ticket{RunID: other.ID, Key: "XY-9", State: StateDone}); err != nil {
		t.Fatal(err)
	}
	r.tracker.unblock("DEV-1")
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want built once XY-9 merged in run %d", got, other.ID)
	}
}

// blockerIn records the blocker b in another run, left in state.
func blockerIn(t *testing.T, r *rig, b store.Ticket, state string) {
	t.Helper()
	ctx := context.Background()
	other := otherRun(t, r, b.Key, b.State)
	b.RunID = other.ID
	if err := r.store.SaveTicket(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetRunState(ctx, other.ID, state); err != nil {
		t.Fatal(err)
	}
}

// A blocker outside the run keeps it open wherever it stands, the run
// polling the tracker until it is done: only a person's wait ends a run
func TestARunStaysOpenForABlockerOutsideItWhereverItStands(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		state string
		pr    int
		run   string
		open  bool
		later bool // the run checks an hour on
	}{
		{name: "building in a running run", state: StateBuilding, run: store.RunRunning, open: true},
		{name: "pull request open in a stopped run", state: StateReview, pr: 4, run: store.RunStopped, open: true},
		{name: "held in a stopped run", state: StateHeld, run: store.RunStopped, open: true},
		{name: "merged a moment ago, the tracker not caught up", state: StateDone, pr: 4, run: store.RunRunning, open: true},
		{name: "merged long ago", state: StateDone, pr: 4, run: store.RunRunning, later: true, open: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t)
			r.tracker.block(readyTicket("DEV-1"), "XY-9")
			blockerIn(t, r, store.Ticket{Key: "XY-9", State: tt.state, PR: tt.pr}, tt.run)
			s := r.scheduler(t, 1)
			planned(s, "DEV-1")
			if tt.later {
				s.cfg.Clock = func() time.Time { return time.Now().Add(time.Hour) }
			}
			l := newLoop()
			if err := s.launchReady(ctx, l); err != nil {
				t.Fatal(err)
			}
			if got := !s.ends(ctx, l); got != tt.open {
				t.Errorf("run stays open = %v, want %v", got, tt.open)
			}
		})
	}
}
