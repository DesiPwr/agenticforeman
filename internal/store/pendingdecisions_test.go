package store

import (
	"context"
	"testing"
)

// ids are the decisions' ids, in order.
func ids(ds []PersonDecision) []int64 {
	out := make([]int64, len(ds))
	for i, d := range ds {
		out[i] = d.ID
	}
	return out
}

// Every run's answered decisions not yet applied are listed, oldest first;
// open and applied ones are not.
func TestUnappliedPersonDecisionsSpanEveryRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first := mustCreateRun(t, s)
	other, err := s.CreateRun(ctx, Run{Epic: "e", StartedBy: "n", State: "stopped", Repo: "o/other"})
	if err != nil {
		t.Fatal(err)
	}
	fileTestDecision(t, s, first.ID, "DEV-138")
	applied := fileTestDecision(t, s, first.ID, "DEV-138")
	a := fileTestDecision(t, s, first.ID, "DEV-138")
	b := fileTestDecision(t, s, other.ID, "DEV-137")
	for _, d := range []PersonDecision{applied, a, b} {
		if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkPersonDecisionApplied(ctx, applied.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.UnappliedPersonDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if g := ids(got); len(g) != 2 || g[0] != a.ID || g[1] != b.ID {
		t.Fatalf("UnappliedPersonDecisions = %v, want [%d %d]", g, a.ID, b.ID)
	}
}

// A run's pending decisions are those still open or answered and not
// applied that it filed or that name one of its tickets.
func TestRunPendingPersonDecisions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-137", State: "held"}); err != nil {
		t.Fatal(err)
	}
	open := fileTestDecision(t, s, run.ID, "DEV-138")
	answered := fileTestDecision(t, s, run.ID, "DEV-138")
	applied := fileTestDecision(t, s, run.ID, "DEV-138")
	// Filed in another run, about DEV-137, one of this run's tickets.
	theirs := fileTestDecision(t, s, other.ID, "DEV-137")
	for _, d := range []PersonDecision{answered, applied} {
		if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkPersonDecisionApplied(ctx, applied.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.RunPendingPersonDecisions(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{open.ID, answered.ID, theirs.ID}
	if g := ids(got); len(g) != len(want) || g[0] != want[0] || g[1] != want[1] || g[2] != want[2] {
		t.Fatalf("RunPendingPersonDecisions = %v, want %v", g, want)
	}
	none, err := s.RunPendingPersonDecisions(ctx, other.ID+100)
	if err != nil || len(none) != 0 {
		t.Fatalf("a run with none: %v, %v; want none", ids(none), err)
	}
}
