package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// samePlan makes run a rerun of from's approved plan, as a person's resume
// does.
func samePlan(t *testing.T, s *Store, run, from Run) {
	t.Helper()
	if err := s.SetRunPlanFrom(context.Background(), run.ID, from.ID); err != nil {
		t.Fatal(err)
	}
}

// A ticket retried in one plan gets its one retry again
// in a new plan, but not in a rerun of the same plan, however many reruns
// deep.
func TestTicketRetriedCountsWithinAPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first := newRepoRun(t, s, "o/afm")
	if err := s.SaveTicket(ctx, Ticket{RunID: first.ID, Key: "DEV-1", State: "stalled"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTicketRetried(ctx, first.ID, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	resumed, again, replanned := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm")
	samePlan(t, s, resumed, first)
	samePlan(t, s, again, resumed)
	if !retriedIn(t, s, resumed) || !retriedIn(t, s, again) {
		t.Error("TicketRetried = false in a rerun of the plan it was retried in, want true")
	}
	if retriedIn(t, s, replanned) {
		t.Error("TicketRetried = true in a new plan, want false: a new plan gives it its retry again")
	}
}

func TestSetRunPlanFromMisses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/afm")
	if err := s.SetRunPlanFrom(ctx, run.ID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRunPlanFrom of no run = %v, want ErrNotFound", err)
	}
	if err := s.SetRunPlanFrom(ctx, 999, run.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRunPlanFrom to no run = %v, want ErrNotFound", err)
	}
}

// Granted surfaces in one run, moved by a resume, then planned
// again in a later run after one that granted it nothing. The later run carries
// every surface it was granted, from whichever earlier run granted it.
func TestGrantProducedLeasesCarriesEverySurfaceGrantedInEarlierRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a := carryRun(t, s, "o/afm")
	grantTo(t, s, a.ID, "routes", "DEV-406")
	grantTo(t, s, a.ID, "migrations", "DEV-406")
	if err := s.SaveTicket(ctx, Ticket{RunID: a.ID, Key: "DEV-406", State: "moved"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseTicketLeases(ctx, a.ID, "DEV-406", "ticket left building"); err != nil {
		t.Fatal(err)
	}
	mid := carryRun(t, s, "o/afm")
	if err := s.SaveTicket(ctx, Ticket{RunID: mid.ID, Key: "DEV-406", State: "resumed"}); err != nil {
		t.Fatal(err)
	}
	b := carryRun(t, s, "o/afm")
	got, err := s.GrantProducedLeases(ctx, b.ID, "DEV-406")
	if err != nil || len(got) != 2 {
		t.Fatalf("GrantProducedLeases = %+v, %v; want both surfaces carried", got, err)
	}
	for _, l := range got {
		if l.CarriedRun != a.ID || l.State != LeaseGranted {
			t.Errorf("lease %+v, want granted, carried from run %d", l, a.ID)
		}
	}
}

// Another ticket holding a carried surface alone makes the ticket wait,
// naming the surface, the holder and the run that granted it, with nothing
// granted, rather than start without it and be refused at push.
func TestGrantProducedLeasesWaitsForACarriedSurfaceAnotherHolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, _ := heldRun(t, s, "DEV-406", "held")
	b := carryRun(t, s, "o/afm")
	grantTo(t, s, b.ID, "migrations", "DEV-404")
	got, err := s.GrantProducedLeases(ctx, b.ID, "DEV-406")
	var held *LeaseHeldError
	if !errors.As(err, &held) || !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("GrantProducedLeases = %+v, %v; want a LeaseHeldError", got, err)
	}
	if held.Surface != SurfaceRef("o/afm", "migrations") || held.Holder != "DEV-404" || held.CarriedRun != a.ID {
		t.Errorf("LeaseHeldError = %+v, want migrations held by DEV-404, carried from run %d", held, a.ID)
	}
	for _, want := range []string{"migrations", "DEV-404", fmt.Sprintf("run %d", a.ID)} {
		if !strings.Contains(held.Waits(), want) {
			t.Errorf("Waits() = %q does not name %q", held.Waits(), want)
		}
	}
	if leases := mustLeases(t, s, b.ID, "DEV-406"); len(leases) != 0 {
		t.Errorf("leases granted to DEV-406 = %+v, want none while it waits", leases)
	}
	// Beside allows it: both hold it.
	beside := func(surface, holder string) bool { return surface == "migrations" && holder == "DEV-404" }
	if got, err := s.GrantProducedLeasesBeside(ctx, b.ID, "DEV-406", beside); err != nil || len(got) != 1 {
		t.Errorf("GrantProducedLeasesBeside = %+v, %v; want migrations carried beside DEV-404", got, err)
	}
}

func TestLeaseHeldErrorWaitsForAProducedSurface(t *testing.T) {
	t.Parallel()
	e := &LeaseHeldError{What: "grant", Surface: "routes", Holder: "DEV-2"}
	if got := e.Waits(); got != "waits for a surface it produces" {
		t.Errorf("Waits() = %q, want the produced-surface text", got)
	}
}

func mustLeases(t *testing.T, s *Store, runID int64, ticket string) []Lease {
	t.Helper()
	all, err := s.ListLeases(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []Lease
	for _, l := range all {
		if l.TicketKey == ticket {
			out = append(out, l)
		}
	}
	return out
}
