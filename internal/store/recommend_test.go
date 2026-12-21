package store

import (
	"context"
	"errors"
	"testing"
)

// The architect's judgement replaces an open decision's recommendation and
// its reason; an answered one, or an option it does not have, is refused.
func TestRecommendPersonDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID)

	if err := s.RecommendPersonDecision(ctx, d.ID, 2, "the architect: it changes clause 4.2"); err != nil {
		t.Fatal(err)
	}
	got, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil || got.Recommended != 2 || got.Reason != "the architect: it changes clause 4.2" {
		t.Fatalf("decision = %+v, %v; want option 2 recommended with the architect's reason", got, err)
	}
	if err := s.RecommendPersonDecision(ctx, d.ID, 3, "no such option"); err == nil {
		t.Error("an option the decision lacks was accepted")
	}
	if err := s.RecommendPersonDecision(ctx, d.ID, 1, ""); err == nil {
		t.Error("a recommendation with no reason was accepted")
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecommendPersonDecision(ctx, d.ID, 1, "too late"); !errors.Is(err, ErrClosed) {
		t.Errorf("recommending an answered decision: err = %v, want ErrClosed", err)
	}
}
