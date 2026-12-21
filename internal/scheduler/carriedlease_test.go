package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// carriedRig is the rig's first run granted
// DEV-1 the surface db and left it moved, and the rig now builds a later
// run, a new plan that gives DEV-1 nothing on db, where DEV-2 holds db
// alone. It returns the rig and the earlier run.
func carriedRig(t *testing.T) (*rig, int64) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	earlier := r.runID
	r.linkSurface(t, "db", []string{"db/**"}, nil)
	lease, err := r.store.RequestLease(ctx, store.Lease{RunID: earlier, Surface: "db", TicketKey: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetLeaseState(ctx, earlier, lease.ID, store.LeaseGranted, "the architect granted it"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: earlier, Key: "DEV-1", State: StateMoved, Branch: "afm/dev-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ReleaseTicketLeases(ctx, earlier, "DEV-1", "ticket left building"); err != nil {
		t.Fatal(err)
	}
	later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID = later.ID
	r.linkSurface(t, "db", []string{"db/**"}, map[string]string{"DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	r.tracker.state["DEV-2"] = "In Progress"
	return r, earlier
}

// A ticket whose earlier run granted it a surface another ticket now holds
// alone waits, saying which surface, which run and which holder, rather
// than start without it and stall at its push. Once the holder lets go it
// starts with the surface carried over.
func TestARePlannedTicketWaitsForASurfaceItWasGrantedThatAnotherHolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, earlier := carriedRig(t)
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if startedIn(t, l, "DEV-1") {
		t.Fatal("DEV-1 started while DEV-2 holds db, which its branch already changes")
	}
	tk := r.ticket(t, "DEV-1")
	if tk.State != StateQueued {
		t.Fatalf("DEV-1 = %s, want it queued and waiting, not stalled or held", tk.State)
	}
	for _, want := range []string{"db", "DEV-2", fmt.Sprintf("run %d", earlier)} {
		if !strings.Contains(tk.Waits, want) {
			t.Errorf("DEV-1 waits %q, want it to name %q", tk.Waits, want)
		}
	}

	if _, err := r.store.ReleaseTicketLeases(ctx, r.runID, "DEV-2", "its pull request only waits"); err != nil {
		t.Fatal(err)
	}
	s.polled(ctx, l)
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-1") {
		t.Fatalf("DEV-1 = %s, want it building once DEV-2 let go of db", r.ticket(t, "DEV-1").State)
	}
	leases, err := r.store.ListLeases(ctx, r.runID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(leases, func(l store.Lease) bool {
		return l.TicketKey == "DEV-1" && l.Surface == "db" && l.CarriedRun == earlier
	}) {
		t.Errorf("leases in the new run = %+v, want DEV-1's db carried from run %d", leases, earlier)
	}
}
