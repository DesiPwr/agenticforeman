package store

import (
	"context"
	"errors"
	"testing"
)

// A ticket whose overlap with the holder of a surface allowing one holder
// is classed additive holds it beside them; any other holder
// still keeps it waiting.
func TestGrantProducedLeasesBesideAnAdditiveHolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "screen")
	link(t, s, run.ID, "XY-4080", "screen", RelProduces)
	held := grantedLease(t, s, run.ID, "screen", "XY-4077")
	beside := func(surface, holder string) bool { return surface == "screen" && holder == "XY-4077" }

	if _, err := s.GrantProducedLeasesBeside(ctx, run.ID, "XY-4080", nil); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("grant with no pair classed = %v, want ErrLeaseHeld", err)
	}
	got, err := s.GrantProducedLeasesBeside(ctx, run.ID, "XY-4080", beside)
	if err != nil || len(got) != 1 || got[0].TicketKey != "XY-4080" {
		t.Fatalf("grant beside XY-4077 = %+v, %v; want XY-4080 granted screen", got, err)
	}

	if err := s.SetLeaseState(ctx, run.ID, held.ID, LeaseReleased, "done"); err != nil {
		t.Fatal(err)
	}
	link(t, s, run.ID, "XY-4081", "screen", RelProduces)
	if _, err := s.GrantProducedLeasesBeside(ctx, run.ID, "XY-4081", beside); !errors.Is(err, ErrLeaseHeld) {
		t.Errorf("grant to a ticket not classed beside XY-4080 = %v, want ErrLeaseHeld", err)
	}
}
