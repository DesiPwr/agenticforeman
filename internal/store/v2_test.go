package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestTicketKeepsItsStartTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	start := fixedNow
	s.now = func() time.Time { return start }
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-28", State: "building"}); err != nil {
		t.Fatal(err)
	}
	later := start.Add(5 * time.Minute)
	s.now = func() time.Time { return later }
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-28", State: "review", PR: 8}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, run.ID, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if !got.StartedAt.Equal(start) || !got.UpdatedAt.Equal(later) {
		t.Errorf("StartedAt %v, UpdatedAt %v; want %v and %v", got.StartedAt, got.UpdatedAt, start, later)
	}
}

func TestLatestRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if _, err := s.LatestRun(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LatestRun on an empty store: err = %v, want ErrNotFound", err)
	}
	mustCreateRun(t, s)
	second := mustCreateRun(t, s)
	got, err := s.LatestRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != second.ID {
		t.Errorf("LatestRun = run %d, want %d", got.ID, second.ID)
	}
}

func TestUpgradeFromVersion1(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, migrations[0]+"; PRAGMA user_version = 1;"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO runs (epic, started_by, state, started_at) VALUES ('E', 'n', 'running', '2026-11-26T00:00:00Z');
		INSERT INTO tickets (run_id, key, state, branch, pr, attempts, updated_at) VALUES (1, 'DEV-1', 'done', '', 0, 1, '2026-11-26T01:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open a version 1 store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	got, err := s.GetTicket(ctx, 1, "DEV-1")
	if err != nil {
		t.Fatalf("GetTicket after upgrade: %v", err)
	}
	// An old ticket's start time is unknown, so it takes its last update.
	if want := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC); !got.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", got.StartedAt, want)
	}
}

func TestRunRecordsTheAfmVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	created, err := s.CreateRun(ctx, Run{Epic: "E", StartedBy: "n", State: "running", Version: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRun(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "v0.1.0" {
		t.Errorf("Version = %q, want v0.1.0", got.Version)
	}
}

func TestTicketRecordsWhenItsPullRequestOpened(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	save := func(after time.Duration, state string, pr int) {
		t.Helper()
		s.now = func() time.Time { return fixedNow.Add(after) }
		if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-40", State: state, PR: pr}); err != nil {
			t.Fatal(err)
		}
	}
	opened := func() time.Time {
		t.Helper()
		got, err := s.GetTicket(ctx, run.ID, "DEV-40")
		if err != nil {
			t.Fatal(err)
		}
		return got.PROpenedAt
	}

	save(0, "building", 0)
	if got := opened(); !got.IsZero() {
		t.Errorf("PROpenedAt with no pull request = %v, want zero", got)
	}
	save(3*time.Minute, "review", 11)
	save(7*time.Hour, "done", 11)
	if got, want := opened(), fixedNow.Add(3*time.Minute); !got.Equal(want) {
		t.Errorf("PROpenedAt = %v, want the time the pull request opened, %v", got, want)
	}
}

func TestUpgradeFromVersion3LeavesPROpenedUnknown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	old := migrations[0] + ";" + migrations[1] + ";" + migrations[2] + "; PRAGMA user_version = 3;"
	if _, err := db.ExecContext(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO runs (epic, started_by, state, started_at) VALUES ('E', 'n', 'running', '2026-11-26T00:00:00Z');
		INSERT INTO tickets (run_id, key, state, branch, pr, attempts, updated_at, started_at)
		VALUES (1, 'DEV-38', 'review', 'b', 11, 1, '2026-11-26T00:03:00Z', '2026-11-26T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open a version 3 store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	// A later save, such as the merge, must not pass for the opening.
	if err := s.SaveTicket(ctx, Ticket{RunID: 1, Key: "DEV-38", State: "done", Branch: "b", PR: 11, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, 1, "DEV-38")
	if err != nil {
		t.Fatalf("GetTicket after upgrade: %v", err)
	}
	if !got.PROpenedAt.IsZero() {
		t.Errorf("PROpenedAt = %v, want zero: an old store never recorded it", got.PROpenedAt)
	}
}
