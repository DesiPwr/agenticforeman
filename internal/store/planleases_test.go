package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func link(t *testing.T, s *Store, runID int64, ticket, surface, rel string) {
	t.Helper()
	if err := s.LinkTicketSurface(context.Background(), TicketSurface{RunID: runID, TicketKey: ticket, Surface: surface, Relation: rel}); err != nil {
		t.Fatal(err)
	}
}

func TestGrantProducedLeases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "db", "ui")
	link(t, s, run.ID, "DEV-1", "api", RelProduces)
	link(t, s, run.ID, "DEV-1", "db", RelProduces)
	link(t, s, run.ID, "DEV-1", "ui", RelConsumes)

	got, err := s.GrantProducedLeases(ctx, run.ID, "DEV-1")
	if err != nil {
		t.Fatalf("GrantProducedLeases: %v", err)
	}
	if len(got) != 2 || got[0].Surface != "api" || got[1].Surface != "db" {
		t.Fatalf("granted %+v, want api and db", got)
	}
	leases, err := s.ListLeases(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 2 {
		t.Fatalf("leases = %+v, want two, none on the consumed surface", leases)
	}
	for _, l := range leases {
		if l.State != LeaseGranted || l.TicketKey != "DEV-1" || l.Reason != PlanGrantReason {
			t.Errorf("lease %+v, want granted to DEV-1 by the plan", l)
		}
	}
	checkGrantEvents(t, s, run.ID, got)

	// Granting again, as when a build resumes, adds nothing.
	again, err := s.GrantProducedLeases(ctx, run.ID, "DEV-1")
	if err != nil || len(again) != 0 {
		t.Errorf("second grant = %+v, %v, want none", again, err)
	}
}

// checkGrantEvents checks the run's events are one lease_granted per lease.
func checkGrantEvents(t *testing.T, s *Store, runID int64, granted []Lease) {
	t.Helper()
	events, err := s.ListEvents(context.Background(), runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != len(granted) {
		t.Fatalf("events = %+v, want one per grant", events)
	}
	for i, e := range events {
		var body map[string]any
		if err := json.Unmarshal([]byte(e.Body), &body); err != nil {
			t.Fatal(err)
		}
		l := granted[i]
		if e.Kind != EventLeaseGranted || e.Subject != l.Surface || body["ticket"] != l.TicketKey || body["lease"] != float64(l.ID) {
			t.Errorf("event %+v, want lease_granted for %s", e, l.Surface)
		}
	}
}

func TestGrantProducedLeasesWaitsForAnotherHolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "db")
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "routes", Paths: []string{"routes/"}, Additive: true}); err != nil {
		t.Fatal(err)
	}
	link(t, s, run.ID, "DEV-2", "routes", RelProduces)
	link(t, s, run.ID, "DEV-2", "api", RelProduces)
	link(t, s, run.ID, "DEV-2", "db", RelProduces)
	grantedLease(t, s, run.ID, "routes", "DEV-3") // additive: shared
	held := grantedLease(t, s, run.ID, "api", "DEV-1")

	_, err := s.GrantProducedLeases(ctx, run.ID, "DEV-2")
	if !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("GrantProducedLeases = %v, want ErrLeaseHeld", err)
	}
	// Nothing is granted while one surface is held, so the ticket does not
	// sit on db while it waits for api.
	if got := leaseStates(t, s, run.ID); len(got) != 2 {
		t.Fatalf("leases = %v, want only the two held before", got)
	}

	if err := s.SetLeaseState(ctx, run.ID, held.ID, LeaseReleased, "done"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GrantProducedLeases(ctx, run.ID, "DEV-2")
	if err != nil || len(got) != 3 {
		t.Errorf("after the release = %+v, %v, want three grants", got, err)
	}
}

// A fix round leases only the produced surfaces its push touches, waits for
// one another ticket holds, and never leases one it does not produce.
func TestGrantProducedLeasesOnLeasesOnlyTheNamedSurfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "db", "ui")
	link(t, s, run.ID, "DEV-1", "api", RelProduces)
	link(t, s, run.ID, "DEV-1", "db", RelProduces)
	link(t, s, run.ID, "DEV-1", "ui", RelConsumes)
	link(t, s, run.ID, "DEV-2", "db", RelProduces)
	if _, err := s.GrantProducedLeases(ctx, run.ID, "DEV-2"); err != nil {
		t.Fatal(err)
	}

	got, err := s.GrantProducedLeasesOn(ctx, run.ID, "DEV-1", []string{"api", "ui"}, nil)
	if err != nil || len(got) != 1 || got[0].Surface != "api" || got[0].Reason != FixGrantReason {
		t.Fatalf("grant on api and ui = %+v, %v, want api alone, for the fix", got, err)
	}
	if none, err := s.GrantProducedLeasesOn(ctx, run.ID, "DEV-1", nil, nil); err != nil || len(none) != 0 {
		t.Errorf("grant on nothing = %+v, %v, want none", none, err)
	}
	var held *LeaseHeldError
	if _, err := s.GrantProducedLeasesOn(ctx, run.ID, "DEV-1", []string{"db"}, nil); !errors.As(err, &held) || held.Holder != "DEV-2" || held.Surface != "db" {
		t.Fatalf("grant on db = %v, want it held by DEV-2", err)
	}

	if _, err := s.ReleaseTicketLeases(ctx, run.ID, "DEV-2", "done"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GrantProducedLeasesOn(ctx, run.ID, "DEV-1", []string{"db"}, nil); err != nil || len(got) != 1 || got[0].Surface != "db" {
		t.Errorf("grant on db once released = %+v, %v, want db", got, err)
	}
}

// A push leases the named surfaces of its ticket's repo whatever the plan
// links them to, skips one it holds or that is not a surface, and waits for
// one another ticket holds.
func TestGrantPushLeasesLeasesSurfacesOutsideThePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "db", "e2e")
	link(t, s, run.ID, "DEV-1", "api", RelProduces)
	link(t, s, run.ID, "DEV-2", "db", RelProduces)
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if _, err := s.GrantProducedLeases(ctx, run.ID, key); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.GrantPushLeases(ctx, run.ID, "DEV-1", []string{"api", "e2e", "nowhere"}, nil)
	if err != nil || len(got) != 1 || got[0].Surface != "e2e" || got[0].Reason != PushGrantReason {
		t.Fatalf("grant on api, e2e and nowhere = %+v, %v, want e2e alone, for the push", got, err)
	}
	if none, err := s.GrantPushLeases(ctx, run.ID, "DEV-1", nil, nil); err != nil || len(none) != 0 {
		t.Errorf("grant on nothing = %+v, %v, want none", none, err)
	}
	var held *LeaseHeldError
	if _, err := s.GrantPushLeases(ctx, run.ID, "DEV-1", []string{"db"}, nil); !errors.As(err, &held) || held.Holder != "DEV-2" || held.Surface != "db" {
		t.Fatalf("grant on db = %v, want it held by DEV-2", err)
	}
}

func TestProducedSurfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "db", "ui")
	link(t, s, run.ID, "DEV-1", "db", RelProduces)
	link(t, s, run.ID, "DEV-1", "api", RelProduces)
	link(t, s, run.ID, "DEV-1", "ui", RelConsumes)
	got, err := s.ProducedSurfaces(ctx, run.ID, "DEV-1")
	if err != nil || len(got) != 2 || got[0].Surface != "api" || got[1].Surface != "db" {
		t.Errorf("ProducedSurfaces = %+v, %v, want api and db", got, err)
	}
}
