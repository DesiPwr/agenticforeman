package store

import (
	"context"
	"slices"
	"testing"
)

func TestUsageTotals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)
	if got, err := s.UsageTotals(ctx, run.ID); err != nil || len(got) != 0 {
		t.Fatalf("no turns: %v, %v; want none and no error", got, err)
	}
	turns := []TurnUsage{
		{RunID: run.ID, Role: "builder", Agent: "builder-DEV-2", Ticket: "DEV-2", Tokens: Tokens{Input: 10, CacheWrite: 20, CacheRead: 30, Output: 40, CostUSD: 0.5}},
		{RunID: run.ID, Role: "builder", Agent: "builder-DEV-2", Ticket: "DEV-2", Tokens: Tokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, CostUSD: 0.25}},
		{RunID: run.ID, Role: "reviewer", Ticket: "DEV-2", Tokens: Tokens{Input: 5, Output: 6, CostUSD: 0.125}},
		{RunID: run.ID, Role: "architect", Agent: "architect", Tokens: Tokens{Input: 7, CostUSD: 1}},
		{RunID: other.ID, Role: "builder", Ticket: "DEV-2", Tokens: Tokens{Input: 1000}},
	}
	for _, u := range turns {
		got, err := s.RecordTurnUsage(ctx, u)
		if err != nil {
			t.Fatalf("RecordTurnUsage: %v", err)
		}
		if got.ID == 0 || got.CreatedAt.IsZero() {
			t.Errorf("recorded %+v, want ID and CreatedAt filled", got)
		}
	}
	got, err := s.UsageTotals(ctx, run.ID)
	if err != nil {
		t.Fatalf("UsageTotals: %v", err)
	}
	want := []UsageTotal{
		{Ticket: "", Role: "architect", Turns: 1, Tokens: Tokens{Input: 7, CostUSD: 1}},
		{Ticket: "DEV-2", Role: "builder", Turns: 2, Tokens: Tokens{Input: 11, CacheWrite: 22, CacheRead: 33, Output: 44, CostUSD: 0.75}},
		{Ticket: "DEV-2", Role: "reviewer", Turns: 1, Tokens: Tokens{Input: 5, Output: 6, CostUSD: 0.125}},
	}
	if !slices.Equal(got, want) {
		t.Errorf("UsageTotals = %+v\nwant %+v", got, want)
	}
}

func TestRecordTurnUsageNeedsTheRun(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	if _, err := s.RecordTurnUsage(context.Background(), TurnUsage{RunID: 99, Role: "builder"}); err == nil {
		t.Fatal("RecordTurnUsage for a missing run: no error")
	}
}

func TestTokensAdd(t *testing.T) {
	t.Parallel()
	a := Tokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, CostUSD: 0.5}
	if got, want := a.Add(a), (Tokens{Input: 2, CacheWrite: 4, CacheRead: 6, Output: 8, CostUSD: 1}); got != want {
		t.Errorf("Add = %+v, want %+v", got, want)
	}
	if !(Tokens{}).IsZero() || a.IsZero() || !(Tokens{CostUSD: 0}).IsZero() || (Tokens{CostUSD: 0.1}).IsZero() {
		t.Error("IsZero is wrong")
	}
}
