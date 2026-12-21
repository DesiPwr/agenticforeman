package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The tests here are not parallel: they race real lock waits against
// SQLite's busy timeout and a time limit, which other tests' load would
// break. Go runs them before the parallel tests, alone.

// Hooks open the store on every agent tool call while afm run writes to it.
// Opening a current store must not wait for the write lock, or a long write
// makes the hook time out and deny the tool call.
func TestOpenOfACurrentStoreTakesNoWriteLock(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "current.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	writer, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, err := writer.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = writer.ExecContext(ctx, "ROLLBACK") }()

	start := time.Now()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("open while another connection holds the write lock: %v", err)
	}
	_ = s.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("open took %v, want no wait for the write lock", elapsed)
	}
}

// afm status and a freshly upgraded afm run can open one old store at the
// same moment. Only one may migrate it; the others must see the result, not
// apply the same migration twice ("duplicate column name").
func TestConcurrentOpenOfAnOldStore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	// Made the way afm makes stores (same pragmas, so already in WAL mode).
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, migrations[0]+";"+migrations[1]+"; PRAGMA user_version = 2;"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			s, err := Open(ctx, path)
			if err == nil {
				err = s.Close()
			}
			errs[i] = err
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("open %d: %v", i, err)
		}
	}

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(migrations) {
		t.Errorf("schema version %d, want %d", version, len(migrations))
	}
}

// The conductor and each agent's hub process write one store at once. A
// transaction that reads before it writes must wait for the other writer,
// not fail with "database is locked" when the other commits first.
func TestTransactionsThatReadThenWriteWaitForEachOther(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	stores := make([]*Store, 2)
	for i := range stores {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		stores[i] = s
	}
	run := mustCreateRun(t, stores[0])
	saveSurfaces(t, stores[0], run.ID, "api", "db")

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 20 {
		s, surface := stores[i%2], []string{"api", "db"}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			cv, err := s.ProposeContract(ctx, run.ID, surface, "builder-DEV-1", "text")
			if err == nil {
				err = s.FreezeContract(ctx, run.ID, surface, cv.Version)
			}
			// A newer version frozen first makes this one stale, as it should.
			if err != nil && !errors.Is(err, ErrStaleFreeze) {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
