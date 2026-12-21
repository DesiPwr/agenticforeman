package store

import (
	"context"
	"testing"
	"time"
)

func TestFailedFilingsAreCountedUntilATicketIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	d := fileTestDecision(t, s, run.ID)
	retry := time.Date(2026, 12, 6, 13, 30, 0, 0, time.UTC)
	for _, msg := range []string{"jira is down", "jira is still down"} {
		if err := s.FailPersonDecisionFiling(ctx, d.ID, msg, retry); err != nil {
			t.Fatalf("FailPersonDecisionFiling: %v", err)
		}
	}
	got, _ := s.PersonDecisionByID(ctx, d.ID)
	if got.TrackerAttempts != 2 || got.TrackerError != "jira is still down" || !got.TrackerRetryAt.Equal(retry) {
		t.Fatalf("got attempts %d, error %q, retry %v; want 2, the last error and its retry time",
			got.TrackerAttempts, got.TrackerError, got.TrackerRetryAt)
	}
	// A ticket kept clears the failure; a note on it is kept after.
	if err := s.SetPersonDecisionTicket(ctx, d.ID, "XY-4065", "https://jira/XY-4065", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PersonDecisionByID(ctx, d.ID); got.TrackerError != "" {
		t.Fatalf("error after a ticket was kept = %q, want none", got.TrackerError)
	}
	if err := s.NotePersonDecisionTracker(ctx, d.ID, "reads back with another title"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.PersonDecisionByID(ctx, d.ID)
	if got.TrackerKey != "XY-4065" || got.TrackerError != "reads back with another title" || got.TrackerAttempts != 2 {
		t.Fatalf("got %+v, want the ticket kept with its note", got)
	}
}
