// Package storetest opens stores for other packages' tests. Migrating a new
// store takes most of a second under the race detector, so the migration
// runs once per test binary and each test gets a copy of the migrated file:
// writing it takes a millisecond, and opening it finds nothing to migrate.
package storetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// migrated is the bytes of a store file with every migration applied.
var migrated = sync.OnceValues(func() ([]byte, error) {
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
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file this function made in its own temporary folder.
	if err != nil {
		return nil, fmt.Errorf("read the migrated store: %w", err)
	}
	return data, nil
})

// Seed writes a migrated store file to path, making its folder, so the
// store.Open that follows, by the test or by the code under test, is quick.
func Seed(t testing.TB, path string) {
	t.Helper()
	data, err := migrated()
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

// OpenAt opens a new store at path, seeded from the migrated one, and
// closes it when the test ends.
func OpenAt(t testing.TB, path string) *store.Store {
	t.Helper()
	Seed(t, path)
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Open opens a new store in the test's temporary folder.
func Open(t testing.TB) *store.Store {
	t.Helper()
	return OpenAt(t, filepath.Join(t.TempDir(), "afm.db"))
}
