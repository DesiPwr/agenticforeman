package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func actionDecision(runID int64, actions ...TrackerAction) PersonDecision {
	return PersonDecision{
		RunID: runID, Asker: "architect", Question: "Split search speed off XY-4082?",
		Tickets: []string{"XY-4082", "XY-4090"}, Hold: []string{"XY-4082"},
		Options:     []string{"File a fix ticket for search speed and move criteria 2 and 3 to it", "Keep them on XY-4082"},
		Recommended: 1, Reason: "QA failed them twice", Actions: actions,
	}
}

func TestPersonDecisionKeepsItsTrackerActions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	file := TrackerAction{Option: 1, From: "XY-4082", Title: "Search answers in under a second", Criteria: []string{"Search is fast", "Search is cached"}}
	move := TrackerAction{Option: 1, From: "XY-4082", To: "XY-4090", Criteria: []string{"Results are paged"}}
	d, err := s.FilePersonDecision(ctx, actionDecision(run.ID, file, move))
	if err != nil {
		t.Fatalf("FilePersonDecision: %v", err)
	}
	got, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Actions) != 2 || got.Actions[0].Title != file.Title || !slices.Equal(got.Actions[0].Criteria, file.Criteria) ||
		got.Actions[1].To != "XY-4090" || got.Actions[1].From != "XY-4082" {
		t.Fatalf("actions = %+v, want the two filed", got.Actions)
	}
	if acts := got.ActionsOf(1); len(acts) != 2 {
		t.Fatalf("ActionsOf(1) = %+v, want both", acts)
	}
	if acts := got.ActionsOf(2); len(acts) != 0 {
		t.Fatalf("ActionsOf(2) = %+v, want none", acts)
	}
}

func TestPersonDecisionTrackerActionChecks(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	for _, tc := range []struct {
		name string
		a    TrackerAction
		want string
	}{
		{"option out of range", TrackerAction{Option: 3, Title: "x", Criteria: []string{"c"}}, "option 3"},
		{"no criteria", TrackerAction{Option: 1, Title: "x"}, "criteria"},
		{"empty criterion", TrackerAction{Option: 1, Title: "x", Criteria: []string{" "}}, "criteria"},
		{"neither title nor to", TrackerAction{Option: 1, From: "XY-4082", Criteria: []string{"c"}}, "title or to"},
		{"both title and to", TrackerAction{Option: 1, From: "XY-4082", Title: "x", To: "XY-4090", Criteria: []string{"c"}}, "title or to"},
		{"to without from", TrackerAction{Option: 1, To: "XY-4090", Criteria: []string{"c"}}, "from"},
		{"from not affected", TrackerAction{Option: 1, From: "XY-1", Title: "x", Criteria: []string{"c"}}, "XY-1"},
		{"to not affected", TrackerAction{Option: 1, From: "XY-4082", To: "XY-2", Criteria: []string{"c"}}, "XY-2"},
		{"from not held", TrackerAction{Option: 1, From: "XY-4090", Title: "x", Criteria: []string{"c"}}, "hold"},
	} {
		_, err := s.FilePersonDecision(context.Background(), actionDecision(run.ID, tc.a))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.want)
		}
	}
}

func TestReopenPersonDecisionKeepsTheError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID, "DEV-138")
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "go", "naresh"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReopenPersonDecision(ctx, d.ID, "applying option 1 failed: tracker down"); err != nil {
		t.Fatalf("ReopenPersonDecision: %v", err)
	}
	got, err := s.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != PersonDecisionOpen || got.Answer != 0 || got.AnsweredBy != "" || got.ApplyError != "applying option 1 failed: tracker down" {
		t.Fatalf("reopened = %+v, want open with the error", got)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatalf("answer again: %v", err)
	}
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PersonDecisionByID(ctx, d.ID); got.ApplyError != "" {
		t.Fatalf("applied = %+v, want the error cleared", got)
	}
	if err := s.ReopenPersonDecision(ctx, d.ID, "late"); !errors.Is(err, ErrClosed) {
		t.Fatalf("reopen an applied decision: err = %v, want ErrClosed", err)
	}
}
