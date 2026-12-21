package store

import (
	"context"
	"testing"
)

// A held ticket cleared from the inbox stays cleared once, with the first
// reason given; a clear of another run or ticket is apart, and a clear
// with no reason or kind is refused.
func TestClearHeldKeepsTheFirstClearOfATicketInARun(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	r, err := s.CreateRun(ctx, Run{Epic: "DEV-10", StartedBy: "n", State: RunFinished, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.ClearHeld(ctx, HeldClear{RunID: r.ID, TicketKey: "DEV-1", Kind: ClearSuperseded, Reason: "planned again in run 9", By: "afm"})
	if err != nil || !first {
		t.Fatalf("first ClearHeld = %v, %v; want a new clear", first, err)
	}
	again, err := s.ClearHeld(ctx, HeldClear{RunID: r.ID, TicketKey: "DEV-1", Kind: ClearDismissed, Reason: "not needed", By: "ana"})
	if err != nil || again {
		t.Fatalf("second ClearHeld = %v, %v; want the first kept", again, err)
	}
	got, err := s.HeldCleared(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := got["DEV-1"]
	if len(got) != 1 || !ok || c.Kind != ClearSuperseded || c.Reason != "planned again in run 9" || c.By != "afm" || c.CreatedAt.IsZero() {
		t.Errorf("HeldCleared = %+v, want DEV-1 superseded as first cleared", got)
	}
	if other, err := s.HeldCleared(ctx, r.ID+1); err != nil || len(other) != 0 {
		t.Errorf("HeldCleared of another run = %+v, %v; want none", other, err)
	}
	for _, bad := range []HeldClear{
		{RunID: r.ID, TicketKey: "DEV-2", Kind: ClearDismissed, By: "ana"},
		{RunID: r.ID, TicketKey: "DEV-2", Kind: "lost", Reason: "x", By: "ana"},
		{RunID: r.ID, Kind: ClearDismissed, Reason: "x", By: "ana"},
	} {
		if _, err := s.ClearHeld(ctx, bad); err == nil {
			t.Errorf("ClearHeld(%+v) = nil error, want a refusal", bad)
		}
	}
}

// TicketInRuns is a ticket's row in every run where it is in one of the
// states asked for, oldest run first.
func TestTicketInRunsListsTheTicketWhereverItIsInAState(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	for _, state := range []string{"held", "done", "stalled"} {
		r, err := s.CreateRun(ctx, Run{Epic: "DEV-10", StartedBy: "n", State: RunFinished, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range []Ticket{{RunID: r.ID, Key: "DEV-1", State: state}, {RunID: r.ID, Key: "DEV-2", State: "held"}} {
			if err := s.SaveTicket(ctx, tk); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := s.TicketInRuns(ctx, "DEV-1", "held", "stalled")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].State != "held" || got[1].State != "stalled" || got[0].RunID >= got[1].RunID {
		t.Errorf("TicketInRuns = %+v, want DEV-1 held then stalled", got)
	}
}
