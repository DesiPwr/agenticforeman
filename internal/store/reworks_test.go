package store

import (
	"context"
	"testing"
)

func TestReworksWaitUntilTheirRunTakesThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run, other := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm")
	first, err := s.RequestRework(ctx, Rework{RunID: run.ID, TicketKey: "DEV-1", By: "naresh", Note: "rename the flag", PR: 7})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || first.CreatedAt.IsZero() {
		t.Fatalf("RequestRework = %+v, want an ID and a time", first)
	}
	if _, err := s.RequestRework(ctx, Rework{RunID: other.ID, TicketKey: "DEV-2", By: "naresh", Note: "elsewhere", PR: 8}); err != nil {
		t.Fatal(err)
	}
	got, err := s.PendingReworks(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != first.ID || got[0].Note != "rename the flag" || got[0].PR != 7 || got[0].By != "naresh" {
		t.Fatalf("PendingReworks = %+v, want only the run's own request", got)
	}
	if err := s.TakeRework(ctx, first.ID, "round 1"); err != nil {
		t.Fatal(err)
	}
	if got, err = s.PendingReworks(ctx, run.ID); err != nil || len(got) != 0 {
		t.Fatalf("PendingReworks after taking = %+v, %v; want none", got, err)
	}
	all, err := s.ListReworks(ctx, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Outcome != "round 1" || all[0].TakenAt.IsZero() {
		t.Errorf("ListReworks = %+v, want the request taken with its outcome", all)
	}
}

func TestReworkMisses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/afm")
	for name, r := range map[string]Rework{
		"no ticket":  {RunID: run.ID, By: "naresh", Note: "x", PR: 1},
		"no person":  {RunID: run.ID, TicketKey: "DEV-1", Note: "x", PR: 1},
		"no note":    {RunID: run.ID, TicketKey: "DEV-1", By: "naresh", Note: "  ", PR: 1},
		"no request": {RunID: run.ID, TicketKey: "DEV-1", By: "naresh", Note: "x"},
		"no run":     {RunID: 999, TicketKey: "DEV-1", By: "naresh", Note: "x", PR: 1},
	} {
		if _, err := s.RequestRework(ctx, r); err == nil {
			t.Errorf("RequestRework with %s: want an error", name)
		}
	}
	if err := s.TakeRework(ctx, 999, "round 1"); err == nil {
		t.Error("TakeRework of an unknown request: want an error")
	}
}
