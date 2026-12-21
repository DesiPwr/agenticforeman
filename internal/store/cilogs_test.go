package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// A ticket's failed checks' logs are kept per ticket, each fix round's set
// replacing the last, and one ticket's are never another's.
func TestCILogsAreKeptPerTicketAndReplacedEachRound(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	r, err := s.CreateRun(ctx, Run{Epic: "DEV-10", StartedBy: "n", State: RunFinished, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	round := func(key string, pr int, logs ...CILog) {
		t.Helper()
		if err := s.SetCILogs(ctx, r.ID, key, pr, "h1", logs); err != nil {
			t.Fatal(err)
		}
	}
	round("DEV-1", 5, CILog{Check: "e2e", JobID: 7, Log: "old"}, CILog{Check: "lint", JobID: 8, Log: "lint failed"})
	round("DEV-1", 5, CILog{Check: "e2e", JobID: 9, Log: "line 1\nline 2"})
	round("DEV-2", 6, CILog{Check: "test", JobID: 10, Log: "other ticket"})

	got, err := s.CILog(ctx, "DEV-1", "e2e")
	if err != nil {
		t.Fatal(err)
	}
	if got.Log != "line 1\nline 2" || got.JobID != 9 || got.PR != 5 || got.Head != "h1" || got.RunID != r.ID {
		t.Errorf("CILog = %+v, want the latest round's e2e log", got)
	}
	if _, err := s.CILog(ctx, "DEV-1", "lint"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an earlier round's log: err = %v, want ErrNotFound", err)
	}
	if _, err := s.CILog(ctx, "DEV-1", "test"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another ticket's log: err = %v, want ErrNotFound", err)
	}
	names, err := s.CILogChecks(ctx, "DEV-1")
	if err != nil || !slices.Equal(names, []string{"e2e"}) {
		t.Errorf("CILogChecks = %v, %v; want e2e", names, err)
	}
}
