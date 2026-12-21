package store

import (
	"context"
	"errors"
	"testing"
)

// A resume past an open decision answers it and marks it applied
// at once, so no run applies it in between, and it is no longer open.
func TestAnswerPersonDecisionAppliedAnswersAndAppliesAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID, "DEV-138")
	got, err := s.AnswerPersonDecisionApplied(ctx, d.ID, 2, "ana resumed DEV-138", "ana")
	if err != nil {
		t.Fatalf("AnswerPersonDecisionApplied: %v", err)
	}
	if got.State != PersonDecisionAnswered || got.Answer != 2 || got.AnsweredBy != "ana" || got.Note != "ana resumed DEV-138" ||
		got.AppliedAt.IsZero() || got.AppliedBy != "ana" || got.AppliedNote != "ana resumed DEV-138" {
		t.Fatalf("answered = %+v, want answered with option 2 and applied by ana with the note", got)
	}
	unapplied, err := s.RepoUnappliedPersonDecisions(ctx, run.ID)
	if err != nil || len(unapplied) != 0 {
		t.Errorf("unapplied = %+v, %v; want none", unapplied, err)
	}
	if open, err := s.RepoOpenPersonDecisions(ctx, run.ID); err != nil || len(open) != 0 {
		t.Errorf("open = %+v, %v; want none", open, err)
	}
	if _, err := s.AnswerPersonDecisionApplied(ctx, d.ID, 1, "", "bo"); !errors.Is(err, ErrClosed) {
		t.Errorf("a second answer = %v, want ErrClosed", err)
	}
	for _, opt := range []int{0, 3} {
		other := fileTestDecision(t, s, run.ID)
		if _, err := s.AnswerPersonDecisionApplied(ctx, other.ID, opt, "", "ana"); err == nil {
			t.Errorf("option %d accepted, want refused", opt)
		}
	}
	if _, err := s.AnswerPersonDecisionApplied(ctx, 999, 1, "", "ana"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown decision = %v, want ErrNotFound", err)
	}
	if _, err := s.AnswerPersonDecisionApplied(ctx, fileTestDecision(t, s, run.ID).ID, 1, "", " "); err == nil {
		t.Error("an answer with nobody accepted, want refused")
	}
}
