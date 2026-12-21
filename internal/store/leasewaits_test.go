package store

import (
	"context"
	"errors"
	"testing"
)

// claimHeld has DEV-122 hold app.commands and DEV-121 claim it.
func claimHeld(t *testing.T, s *Store, runID int64) (held, claim Lease) {
	t.Helper()
	ctx := context.Background()
	saveSurfaces(t, s, runID, "app.commands")
	held, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: "app.commands", TicketKey: "DEV-122"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetLeaseState(ctx, runID, held.ID, LeaseGranted, "free"); err != nil {
		t.Fatal(err)
	}
	claim, err = s.RequestLease(ctx, Lease{RunID: runID, Surface: "app.commands", TicketKey: "DEV-121", Reason: "new endpoints"})
	if err != nil {
		t.Fatal(err)
	}
	return held, claim
}

func TestWaitLeaseKeepsTheClaimUntilTheHolderLetsGo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	held, claim := claimHeld(t, s, run.ID)

	if err := s.WaitLease(ctx, run.ID, claim.ID, "DEV-122", "fine once DEV-122 is done"); err != nil {
		t.Fatalf("WaitLease: %v", err)
	}
	waits, err := s.WaitingLeases(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := LeaseWait{Request: claim.ID, Surface: "app.commands", Ticket: "DEV-121", Holder: "DEV-122", Reason: "fine once DEV-122 is done"}
	if len(waits) != 1 || waits[0] != want {
		t.Fatalf("waits = %+v, want %+v", waits, want)
	}
	if err := s.GrantWaitingLease(ctx, run.ID, claim.ID, "granted"); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("grant while held = %v, want ErrLeaseHeld", err)
	}

	if err := s.SetLeaseState(ctx, run.ID, held.ID, LeaseReleased, "done"); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantWaitingLease(ctx, run.ID, claim.ID, "granted once DEV-122 released it"); err != nil {
		t.Fatalf("grant after the release: %v", err)
	}
	leases, _ := s.ListLeases(ctx, run.ID)
	if leases[1].State != LeaseGranted || leases[1].Reason != "granted once DEV-122 released it" {
		t.Errorf("claim = %+v, want granted", leases[1])
	}
	if waits, _ := s.WaitingLeases(ctx, run.ID); len(waits) != 0 {
		t.Errorf("waits after the grant = %+v, want none", waits)
	}
}

func TestWaitLeaseOnlyKeepsARequestedClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	held, claim := claimHeld(t, s, run.ID)
	if err := s.WaitLease(ctx, run.ID, held.ID, "DEV-121", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("WaitLease on a granted lease = %v, want ErrNotFound", err)
	}
	if err := s.GrantWaitingLease(ctx, run.ID, claim.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GrantWaitingLease on a claim that never waited = %v, want ErrNotFound", err)
	}
	if err := s.WaitLease(ctx, run.ID, claim.ID, "DEV-122", "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLeaseState(ctx, run.ID, claim.ID, LeaseRefused, "the run ended"); err != nil {
		t.Fatal(err)
	}
	if waits, _ := s.WaitingLeases(ctx, run.ID); len(waits) != 0 {
		t.Errorf("a refused claim still waits: %+v", waits)
	}
}

func TestGrantWaitingLeaseOnAnAdditiveSurfaceIgnoresOtherHolders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	_, claim := claimHeld(t, s, run.ID)
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "app.commands", Paths: []string{"app.commands/"}, Additive: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitLease(ctx, run.ID, claim.ID, "DEV-122", "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.GrantWaitingLease(ctx, run.ID, claim.ID, "granted"); err != nil {
		t.Errorf("GrantWaitingLease on an additive surface = %v, want granted", err)
	}
}
