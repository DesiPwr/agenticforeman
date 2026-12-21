package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC)

// migratedFile is the bytes of a store file with every migration applied,
// made once per test binary. Migrating takes most of a second under the
// race detector; writing a copy takes a millisecond, and opening it finds
// nothing left to migrate. storetest does the same for other packages, but
// importing it here would be a cycle.
var migratedFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "afm-store-")
	if err != nil {
		return nil, fmt.Errorf("make the migrated store's folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "afm.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing the last connection folds the write-ahead log into the file.
	if err := s.Close(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the migrated store: %w", err)
	}
	return data, nil
})

// seedTest writes a migrated store file into a temporary directory and
// returns its path.
func seedTest(t *testing.T) string {
	t.Helper()
	data, err := migratedFile()
	if err != nil {
		t.Fatalf("migrate the template store: %v", err)
	}
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A seeded store is the store a fresh migration makes: the same schema at
// the same version.
func TestSeededTestStoreIsAFreshlyMigratedOne(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	s, err := Open(ctx, fresh)
	if err != nil {
		t.Fatal(err)
	}
	want := schemaText(t, s)
	_ = s.Close()
	seeded, _ := openTest(t)
	if got := schemaText(t, seeded); want == "" || got != want {
		t.Errorf("seeded schema differs from a fresh migration:\n got %s\nwant %s", got, want)
	}
}

// schemaText is a store's version and every schema statement in it.
func schemaText(t *testing.T, s *Store) string {
	t.Helper()
	ctx := t.Context()
	var version string
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	stmts, err := queryAll(ctx, s.db, "schema", func(r scanner) (string, error) {
		var v string
		return v, r.Scan(&v)
	}, "SELECT coalesce(sql, '') FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	return "version " + version + "\n" + strings.Join(stmts, "\n")
}

// openTest opens a store on a real SQLite file in a temporary directory.
func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	path := seedTest(t)
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s.now = func() time.Time { return fixedNow }
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestRunRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)

	created, err := s.CreateRun(ctx, Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if created.ID == 0 {
		t.Fatal("CreateRun returned ID 0")
	}

	got, err := s.GetRun(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	want := Run{ID: created.ID, Epic: "DEV-1", StartedBy: "naresh", State: "running", StartedAt: fixedNow}
	if got != want {
		t.Errorf("GetRun = %+v, want %+v", got, want)
	}

	if err := s.SetRunState(ctx, created.ID, "stopped"); err != nil {
		t.Fatalf("SetRunState: %v", err)
	}
	got, err = s.GetRun(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetRun after SetRunState: %v", err)
	}
	if got.State != "stopped" {
		t.Errorf("State = %q, want %q", got.State, "stopped")
	}
}

func TestRunKeepsTheBuildersAddedPatterns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	created, err := s.CreateRun(ctx, Run{Epic: "DEV-1", State: RunPlanned, BuilderAllow: "Bash(npm *)\nBash(npx *)"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRun(ctx, created.ID)
	if err != nil || got.BuilderAllow != "Bash(npm *)\nBash(npx *)" {
		t.Errorf("GetRun = %+v, %v; want the builder's patterns kept", got, err)
	}
}

func TestTicketRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	first := Ticket{RunID: run.ID, Key: "DEV-22", State: "building", Branch: "feat/dev-22-store", Attempts: 1}
	if err := s.SaveTicket(ctx, first); err != nil {
		t.Fatalf("SaveTicket: %v", err)
	}
	got, err := s.GetTicket(ctx, run.ID, "DEV-22")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	first.UpdatedAt, first.StartedAt = fixedNow, fixedNow
	if got != first {
		t.Errorf("GetTicket = %+v, want %+v", got, first)
	}

	// Saving the same key again updates it rather than adding a second row.
	second := Ticket{RunID: run.ID, Key: "DEV-22", State: "review", Branch: "feat/dev-22-store", PR: 2, Attempts: 2}
	if err := s.SaveTicket(ctx, second); err != nil {
		t.Fatalf("SaveTicket update: %v", err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-23", State: "ready"}); err != nil {
		t.Fatalf("SaveTicket DEV-23: %v", err)
	}

	list, err := s.ListTickets(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	second.UpdatedAt, second.StartedAt, second.PROpenedAt = fixedNow, fixedNow, fixedNow
	want := []Ticket{second, {RunID: run.ID, Key: "DEV-23", State: "ready", UpdatedAt: fixedNow, StartedAt: fixedNow}}
	if len(list) != len(want) {
		t.Fatalf("ListTickets returned %d tickets, want %d: %+v", len(list), len(want), list)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("ListTickets[%d] = %+v, want %+v", i, list[i], want[i])
		}
	}
}

// A ticket listed queued from the run's start keeps why it waits until it
// starts, and its start is when it left the queue, not when it was listed.
func TestQueuedTicketWaitsThenStartsWhenItLeavesTheQueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-2", State: "queued", Waits: "waits for DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetTicket(ctx, run.ID, "DEV-2"); err != nil || got.Waits != "waits for DEV-1" {
		t.Fatalf("GetTicket = %+v, %v; want it to say why it waits", got, err)
	}
	later := fixedNow.Add(time.Hour)
	s.now = func() time.Time { return later }
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-2", State: "queued", Waits: "waits for a free builder"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTicket(ctx, run.ID, "DEV-2"); !got.StartedAt.Equal(fixedNow) || got.Waits != "waits for a free builder" {
		t.Errorf("requeued = %+v; want the new reason and its first listing kept", got)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-2", State: TicketBuilding}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, run.ID, "DEV-2")
	if err != nil || got.Waits != "" || !got.StartedAt.Equal(later) {
		t.Errorf("started = %+v, %v; want no wait and started %v", got, err, later)
	}
}

// A held ticket merged outside afm is done with the pull request that
// merged, and no time is made up for when that pull request opened.
func TestMarkTicketMerged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-7", State: "held", Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTicketMerged(ctx, run.ID, "DEV-7", "done", "dev-7-by-hand", 114); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, run.ID, "DEV-7")
	if err != nil {
		t.Fatal(err)
	}
	want := Ticket{RunID: run.ID, Key: "DEV-7", State: "done", Branch: "dev-7-by-hand", PR: 114, Attempts: 1,
		StartedAt: fixedNow, UpdatedAt: fixedNow}
	if got != want {
		t.Errorf("ticket = %+v, want %+v", got, want)
	}
	if err := s.MarkTicketMerged(ctx, run.ID, "DEV-8", "done", "b", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown ticket: err = %v, want ErrNotFound", err)
	}
}

func TestSessionRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	sessions := []Session{
		{ID: "sess-architect", RunID: run.ID, Role: "architect", Runtime: "claude-cli"},
		{ID: "sess-builder", RunID: run.ID, TicketKey: "DEV-22", Role: "builder", Runtime: "claude-cli"},
	}
	for _, sess := range sessions {
		if err := s.SaveSession(ctx, sess); err != nil {
			t.Fatalf("SaveSession %s: %v", sess.ID, err)
		}
	}

	got, err := s.GetSession(ctx, run.ID, "sess-builder")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	want := sessions[1]
	want.CreatedAt = fixedNow
	if got != want {
		t.Errorf("GetSession = %+v, want %+v", got, want)
	}

	list, err := s.ListSessions(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(list) != 2 || list[0].ID != "sess-architect" || list[1].ID != "sess-builder" {
		t.Errorf("ListSessions = %+v, want architect then builder", list)
	}
}

func TestMissReturnsErrNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)

	tests := []struct {
		name string
		call func() error
	}{
		{name: "run", call: func() error { _, err := s.GetRun(ctx, 999); return err }},
		{name: "set state of missing run", call: func() error { return s.SetRunState(ctx, 999, "stopped") }},
		{name: "ticket", call: func() error { _, err := s.GetTicket(ctx, run.ID, "DEV-404"); return err }},
		{name: "session", call: func() error { _, err := s.GetSession(ctx, run.ID, "nope"); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestUnknownRunIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)

	if err := s.SaveTicket(ctx, Ticket{RunID: 999, Key: "DEV-1", State: "ready"}); err == nil {
		t.Error("SaveTicket for a missing run succeeded, want an error")
	}
	if err := s.SaveSession(ctx, Session{ID: "x", RunID: 999, Role: "builder", Runtime: "claude-cli"}); err == nil {
		t.Error("SaveSession for a missing run succeeded, want an error")
	}
}

func TestDataSurvivesReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-22", State: "ready"}); err != nil {
		t.Fatalf("SaveTicket: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening runs the migrations again; they must not fail or wipe data.
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, err := reopened.GetTicket(ctx, run.ID, "DEV-22")
	if err != nil {
		t.Fatalf("GetTicket after reopen: %v", err)
	}
	if got.State != "ready" {
		t.Errorf("State after reopen = %q, want %q", got.State, "ready")
	}
}

func TestOpenFailsOnBadPath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing-dir", "afm.db")
	if _, err := Open(context.Background(), path); err == nil {
		t.Error("Open in a missing directory succeeded, want an error")
	}
}

func TestClosedStoreReturnsErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	calls := map[string]func() error{
		"CreateRun":    func() error { _, err := s.CreateRun(ctx, Run{Epic: "E", State: "running"}); return err },
		"GetRun":       func() error { _, err := s.GetRun(ctx, run.ID); return err },
		"SetRunState":  func() error { return s.SetRunState(ctx, run.ID, "stopped") },
		"SaveTicket":   func() error { return s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "K", State: "ready"}) },
		"GetTicket":    func() error { _, err := s.GetTicket(ctx, run.ID, "K"); return err },
		"ListTickets":  func() error { _, err := s.ListTickets(ctx, run.ID); return err },
		"SaveSession":  func() error { return s.SaveSession(ctx, Session{ID: "x", RunID: run.ID, Role: "r", Runtime: "c"}) },
		"GetSession":   func() error { _, err := s.GetSession(ctx, run.ID, "x"); return err },
		"ListSessions": func() error { _, err := s.ListSessions(ctx, run.ID); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil {
				t.Fatal("call on a closed store succeeded, want an error")
			}
			if errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want a database error, not ErrNotFound", err)
			}
		})
	}
}

func mustCreateRun(t *testing.T, s *Store) Run {
	t.Helper()
	run, err := s.CreateRun(context.Background(), Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return run
}
