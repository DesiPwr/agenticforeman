package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// migratedStore is the bytes of a store file with every migration applied,
// made once per test binary. Migrating a new store takes about 0.7 s under
// the race detector, most of each test's time here; writing a copy takes a
// millisecond, and opening it finds nothing left to migrate.
var migratedStore = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "afm-store-")
	if err != nil {
		return nil, fmt.Errorf("make the migrated store's folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "afm.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, fmt.Errorf("migrate a store: %w", err)
	}
	// Closing the last connection folds the write-ahead log into the file,
	// so the one file is the whole store.
	if err := st.Close(); err != nil {
		return nil, fmt.Errorf("close the migrated store: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the migrated store: %w", err)
	}
	return data, nil
})

// seedStore writes a migrated store to path, making its folder, so the
// store.Open that follows, by the test or by the code under test, is quick.
func seedStore(t testing.TB, path string) {
	t.Helper()
	data, err := migratedStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// seededStore opens a new store at path, seeded from the migrated one, and
// closes it when the test ends.
func seededStore(t *testing.T, path string) *store.Store {
	t.Helper()
	seedStore(t, path)
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// A seeded store is the store a fresh migration makes: the same schema at
// the same version, and usable.
func TestSeededStoreIsAFreshlyMigratedOne(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	st, err := store.Open(ctx, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	seeded := filepath.Join(t.TempDir(), "nested", "afm.db")
	if _, err := seededStore(t, seeded).CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running"}); err != nil {
		t.Fatalf("CreateRun on a seeded store: %v", err)
	}
	want, got := schemaOf(ctx, t, fresh), schemaOf(ctx, t, seeded)
	if want == "" || got != want {
		t.Errorf("seeded schema differs from a fresh migration:\n got %s\nwant %s", got, want)
	}
}

// schemaOf is a store file's version and every schema statement in it.
func schemaOf(ctx context.Context, t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version string
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, "SELECT coalesce(sql, '') FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := "version " + version
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out += "\n" + s
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
