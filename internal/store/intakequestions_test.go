package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func intakeQuestion(q string, clauses ...string) PersonDecision {
	return PersonDecision{Asker: "intake-review", Question: q, Tickets: []string{"DEV-10"}, Owner: "product",
		Clauses: clauses, Options: []string{"Net", "Gross"}, Recommended: 1, Reason: "the review recommends it"}
}

// An intake's questions have no run: they are kept with the intake and
// reach the inbox beside the runs' decisions.
func TestRecordIntakeReviewFilesItsQuestions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Format: "markdown"},
		[]IntakeClause{{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up."}})
	if err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, s)
	fileTestDecision(t, s, run.ID)
	filed, err := s.RecordIntakeReview(ctx, d.ID, []PersonDecision{
		intakeQuestion("Net or gross totals?", "prd-billing@v1.3#4.2.1.s1"),
		intakeQuestion("Which currency?"),
	})
	if err != nil {
		t.Fatalf("RecordIntakeReview: %v", err)
	}
	if len(filed) != 2 || filed[0].ID == 0 || filed[0].IntakeID != d.ID || filed[0].RunID != 0 || filed[0].State != PersonDecisionOpen {
		t.Fatalf("filed = %+v", filed)
	}
	got, err := s.GetIntake(ctx, d.ID)
	if err != nil || got.ReviewedAt.IsZero() {
		t.Errorf("GetIntake = %+v, %v; want it marked reviewed", got, err)
	}
	qs, err := s.IntakePersonDecisions(ctx, d.ID)
	if err != nil || len(qs) != 2 {
		t.Fatalf("IntakePersonDecisions = %+v, %v", qs, err)
	}
	if qs[0].Owner != "product" || !slices.Equal(qs[0].Clauses, []string{"prd-billing@v1.3#4.2.1.s1"}) || len(qs[1].Clauses) != 0 {
		t.Errorf("questions = %+v, want the owner and clauses kept", qs)
	}
	open, err := s.OpenPersonDecisions(ctx)
	if err != nil || len(open) != 3 {
		t.Errorf("OpenPersonDecisions = %d, %v; want the run's one and the intake's two", len(open), err)
	}
	repo, err := s.RepoOpenPersonDecisions(ctx, run.ID)
	if err != nil || len(repo) != 1 || repo[0].IntakeID != 0 {
		t.Errorf("RepoOpenPersonDecisions = %+v, %v; want only the run's own", repo, err)
	}
	if _, err := s.AnswerPersonDecision(ctx, qs[0].ID, 2, "", "ann"); err != nil {
		t.Errorf("answer an intake question: %v", err)
	}
}

func TestRecordIntakeReviewOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "roles", Version: "1.1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordIntakeReview(ctx, d.ID, nil); err != nil {
		t.Fatalf("a review with no questions: %v", err)
	}
	if _, err := s.RecordIntakeReview(ctx, d.ID, []PersonDecision{intakeQuestion("Again?")}); !errors.Is(err, ErrClosed) {
		t.Errorf("second review err = %v, want ErrClosed", err)
	}
	if _, err := s.RecordIntakeReview(ctx, d.ID+9, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown intake err = %v, want ErrNotFound", err)
	}
	bad := intakeQuestion("No options?")
	bad.Options = nil
	other, _ := s.CreateIntake(ctx, IntakeDoc{Name: "roles", Version: "1.2", Epic: "DEV-1", Format: "markdown"}, nil)
	if _, err := s.RecordIntakeReview(ctx, other.ID, []PersonDecision{bad}); err == nil {
		t.Error("a question with no options was kept")
	}
	if got, _ := s.GetIntake(ctx, other.ID); !got.ReviewedAt.IsZero() {
		t.Error("a refused review still marked the intake reviewed")
	}
}

// A question linked to a ticket already asking it keeps the key; an answer
// there naming no option is kept while it is open, and not changed once a
// person has answered.
func TestLinkedIntakeQuestionKeepsItsTrackerAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd-orbit", Version: "1.0", Epic: "DEV-10", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := intakeQuestion("Net or gross totals?")
	q.TrackerKey = "XY-4037"
	filed, err := s.RecordIntakeReview(ctx, d.ID, []PersonDecision{q})
	if err != nil {
		t.Fatalf("RecordIntakeReview: %v", err)
	}
	id := filed[0].ID
	if err := s.SetPersonDecisionTrackerAnswer(ctx, id, "it depends", "Pat"); err != nil {
		t.Fatalf("SetPersonDecisionTrackerAnswer: %v", err)
	}
	got, _ := s.PersonDecisionByID(ctx, id)
	if got.TrackerKey != "XY-4037" || got.TrackerAnswer != "it depends" || got.TrackerAnswerBy != "Pat" {
		t.Errorf("decision = %+v", got)
	}
	if _, err := s.AnswerPersonDecision(ctx, id, 2, "", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPersonDecisionTrackerAnswer(ctx, id, "later", "Bo"); err != nil {
		t.Fatalf("on an answered decision: %v, want nothing done", err)
	}
	if got, _ = s.PersonDecisionByID(ctx, id); got.TrackerAnswer != "it depends" {
		t.Errorf("tracker answer = %q, want it left once answered", got.TrackerAnswer)
	}
}
