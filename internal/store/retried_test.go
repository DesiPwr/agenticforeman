package store

import (
	"context"
	"errors"
	"testing"
)

func newRepoRun(t *testing.T, s *Store, repo string) Run {
	t.Helper()
	r, err := s.CreateRun(context.Background(), Run{Epic: "E", StartedBy: "naresh", State: RunRunning, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func retriedIn(t *testing.T, s *Store, run Run) bool {
	t.Helper()
	got, err := s.TicketRetried(context.Background(), run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTicketRetriedHoldsAcrossRunsOfThePlanInTheRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first, later, elsewhere := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/other")
	samePlan(t, s, later, first)
	samePlan(t, s, elsewhere, first)
	if err := s.SaveTicket(ctx, Ticket{RunID: first.ID, Key: "DEV-1", State: "stalled"}); err != nil {
		t.Fatal(err)
	}
	if retriedIn(t, s, first) {
		t.Error("TicketRetried before any retry = true, want false")
	}
	if err := s.MarkTicketRetried(ctx, first.ID, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	if !retriedIn(t, s, first) || !retriedIn(t, s, later) {
		t.Error("TicketRetried = false in the run or a later run of the repo, want true")
	}
	if retriedIn(t, s, elsewhere) {
		t.Error("TicketRetried = true in another repo's run, want false")
	}
}

func TestMarkTicketRetriedSurvivesASave(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/afm")
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-1", State: "stalled"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTicketRetried(ctx, run.ID, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	// A later save, as every state change is, keeps the mark.
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-1", State: "building", Attempts: 2}); err != nil {
		t.Fatal(err)
	}
	tk, err := s.GetTicket(ctx, run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if tk.RetriedAt.IsZero() {
		t.Error("RetriedAt is zero after MarkTicketRetried and a save")
	}
}

func TestRetriedMisses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/afm")
	if err := s.MarkTicketRetried(ctx, run.ID, "DEV-9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkTicketRetried of an unsaved ticket: err = %v, want ErrNotFound", err)
	}
	if _, err := s.TicketRetried(ctx, 999, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TicketRetried in no run: err = %v, want ErrNotFound", err)
	}
}
