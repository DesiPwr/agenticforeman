package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// An open decision can take another ticket to hold, as afm's one item for an
// unreachable MCP server takes each ticket that meets it; a ticket it holds
// already is not added twice, and an answered one takes none.
func TestAddPersonDecisionHold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "afm", Kind: PersonDecisionOperator, Question: "Turn it on?",
		Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"}, Options: []string{"Done, retry", "Wait"}, Recommended: 1, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DEV-2", "DEV-2", "DEV-1"} {
		if d, err = s.AddPersonDecisionHold(ctx, d.ID, key); err != nil {
			t.Fatalf("hold %s: %v", key, err)
		}
	}
	want := []string{"DEV-1", "DEV-2"}
	got, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Hold, want) || !slices.Equal(got.Tickets, want) || !slices.Equal(d.Hold, want) {
		t.Errorf("hold %q, tickets %q, returned hold %q; want %q each", got.Hold, got.Tickets, d.Hold, want)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPersonDecisionHold(ctx, d.ID, "DEV-3"); !errors.Is(err, ErrClosed) {
		t.Errorf("hold on an answered decision: %v, want ErrClosed", err)
	}
	// One that held nothing takes its first.
	none, err := s.FilePersonDecision(ctx, PersonDecision{RunID: run.ID, Asker: "afm", Question: "Which?",
		Tickets: []string{"DEV-1"}, Options: []string{"A", "B"}, Recommended: 1, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.AddPersonDecisionHold(ctx, none.ID, "DEV-1"); err != nil || !slices.Equal(got.Hold, []string{"DEV-1"}) {
		t.Errorf("first hold = %q, %v; want DEV-1", got.Hold, err)
	}
	if _, err := s.AddPersonDecisionHold(ctx, d.ID+100, "DEV-3"); !errors.Is(err, ErrNotFound) {
		t.Errorf("hold on no decision: %v, want ErrNotFound", err)
	}
}
