package store

import (
	"context"
	"errors"
	"testing"
)

// An operator's class replaces the plan, keeping its approval, and is
// written as an event a running run reads, together.
func TestOverlapClassedKeepsApprovalAndWritesItsEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := mustCreateRun(t, s)
	if err := s.SavePlan(ctx, r.ID, `{"v":1}`); err != nil {
		t.Fatal(err)
	}
	if err := s.ApprovePlan(ctx, r.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if err := s.OverlapClassed(ctx, r.ID, `{"v":2}`, "XY-4077 XY-4080", `{"class":"additive"}`); err != nil {
		t.Fatalf("OverlapClassed: %v", err)
	}
	p, err := s.GetPlan(ctx, r.ID)
	if err != nil || p.Body != `{"v":2}` || !p.Approved() {
		t.Errorf("plan = %+v, %v; want the new body, still approved", p, err)
	}
	evs, err := s.ListKindEvents(ctx, r.ID, EventOverlapClassed)
	if err != nil || len(evs) != 1 || evs[0].Body != `{"class":"additive"}` || evs[0].Subject != "XY-4077 XY-4080" {
		t.Errorf("events = %+v, %v; want the class", evs, err)
	}
	if err := s.OverlapClassed(ctx, 999, "{}", "x", "{}"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a run with no plan = %v, want ErrNotFound", err)
	}
}

// An operator's release of a contract wait replaces the plan, keeping its
// approval, and is written as an event a running run reads, together.
func TestContractWaitReleasedKeepsApprovalAndWritesItsEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := mustCreateRun(t, s)
	if err := s.SavePlan(ctx, r.ID, `{"v":1}`); err != nil {
		t.Fatal(err)
	}
	if err := s.ApprovePlan(ctx, r.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if err := s.ContractWaitReleased(ctx, r.ID, `{"v":2}`, "XY-4697 XY-4689", `{"ticket":"XY-4697"}`); err != nil {
		t.Fatalf("ContractWaitReleased: %v", err)
	}
	p, err := s.GetPlan(ctx, r.ID)
	if err != nil || p.Body != `{"v":2}` || !p.Approved() {
		t.Errorf("plan = %+v, %v; want the new body, still approved", p, err)
	}
	evs, err := s.ListKindEvents(ctx, r.ID, EventContractWaitReleased)
	if err != nil || len(evs) != 1 || evs[0].Body != `{"ticket":"XY-4697"}` || evs[0].Subject != "XY-4697 XY-4689" {
		t.Errorf("events = %+v, %v; want the release", evs, err)
	}
	if err := s.ContractWaitReleased(ctx, 999, "{}", "x", "{}"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a run with no plan = %v, want ErrNotFound", err)
	}
}
