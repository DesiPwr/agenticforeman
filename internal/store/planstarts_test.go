package store

import (
	"context"
	"errors"
	"testing"
)

// The options a planned run starts with once approved are kept with it and
// read back; a run with none wraps ErrNotFound.
func TestPlanStartIsKeptWithItsRun(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	r, err := s.CreateRun(ctx, Run{Epic: "DEV-10", StartedBy: "n", State: RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PlanStart(ctx, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PlanStart before any save = %v, want ErrNotFound", err)
	}
	want := PlanStart{RunID: r.ID, Options: `{"Builders":3}`, ApproveOnly: true}
	if err := s.SetPlanStart(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.PlanStart(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("PlanStart = %+v, want %+v", got, want)
	}
	if err := s.SetPlanStart(ctx, PlanStart{RunID: r.ID + 99, Options: "{}"}); err == nil {
		t.Error("a plan start for a run that does not exist was kept")
	}
}
