package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// MoveTicket records the run a ticket moved to and clears why it waited;
// a later save keeps the run, and a ticket the run lacks is not found.
func TestMoveTicketRecordsTheRunItMovedTo(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	r, err := s.CreateRun(ctx, Run{Epic: "E", StartedBy: "ana", State: RunStopped})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-1", State: "resumed", Waits: "the next run"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveTicket(ctx, r.ID, "DEV-1", "moved", 9); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, r.ID, "DEV-1")
	if err != nil || got.State != "moved" || got.MovedTo != 9 || got.Waits != "" {
		t.Fatalf("ticket = %+v, %v; want moved to run 9, waiting for nothing", got, err)
	}
	if err := s.SaveTicket(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetTicket(ctx, r.ID, "DEV-1"); err != nil || got.MovedTo != 9 {
		t.Errorf("after a save = %+v, %v; want run 9 kept", got, err)
	}
	if err := s.MoveTicket(ctx, r.ID, "DEV-2", "moved", 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("moving a ticket the run lacks = %v, want ErrNotFound", err)
	}
}

// The migration moves a ticket left resumed in a stopped or finished run
// to the later run that took its resume, as a ticket can be left resumed in
// an earlier run once a later one built it. A resume no run took, and
// a running run's ticket, stay resumed.
func TestMigrationMovesTicketsALaterRunTookTheResumeOf(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	// The store as it was before migration 68.
	before := 67
	for i := range before {
		if _, err := db.ExecContext(ctx, migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	const at = "2026-12-11T07:00:00Z"
	for _, q := range []string{
		`INSERT INTO runs (id, epic, started_by, state, started_at) VALUES
			(8, 'E', 'n', 'stopped', '` + at + `'), (9, 'E', 'n', 'running', '` + at + `'),
			(10, 'E', 'n', 'finished', '` + at + `'), (11, 'E', 'n', 'running', '` + at + `')`,
		`INSERT INTO tickets (run_id, key, state, waits, branch, pr, attempts, updated_at, started_at) VALUES
			(8, 'XY-1', 'resumed', 'w', '', 0, 1, '` + at + `', '` + at + `'), (9, 'XY-1', 'building', '', '', 0, 1, '` + at + `', '` + at + `'),
			(10, 'XY-2', 'resumed', '', '', 0, 1, '` + at + `', '` + at + `'), (11, 'XY-3', 'resumed', '', '', 0, 1, '` + at + `', '` + at + `')`,
		`INSERT INTO resumes (run_id, ticket_key, requested_by, note, reason, waits, session_id, ref, created_at, taken_by) VALUES
			(8, 'XY-1', 'ana', '', '', '', '', '', '` + at + `', 9), (10, 'XY-2', 'ana', '', '', '', '', '', '` + at + `', 0),
			(11, 'XY-3', 'ana', '', '', '', '', '', '` + at + `', 12)`,
		// PRAGMA takes no bound parameters; before is an int the test controls.
		fmt.Sprintf("PRAGMA user_version = %d", before),
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, want := range []Ticket{
		{RunID: 8, Key: "XY-1", State: "moved", MovedTo: 9},
		{RunID: 9, Key: "XY-1", State: "building"},
		{RunID: 10, Key: "XY-2", State: "resumed"},
		{RunID: 11, Key: "XY-3", State: "resumed"},
	} {
		got, err := s.GetTicket(ctx, want.RunID, want.Key)
		if err != nil || got.State != want.State || got.MovedTo != want.MovedTo {
			t.Errorf("run %d's %s = %+v, %v; want %s, moved to %d", want.RunID, want.Key, got, err, want.State, want.MovedTo)
		}
	}
}
