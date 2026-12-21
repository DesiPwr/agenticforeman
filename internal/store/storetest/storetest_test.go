package storetest

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A seeded store is the store a fresh migration makes: the same schema at
// the same version, and usable.
func TestOpenIsAFreshlyMigratedStore(t *testing.T) {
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
	if _, err := OpenAt(t, seeded).CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running"}); err != nil {
		t.Fatalf("CreateRun on a seeded store: %v", err)
	}
	want, got := schemaOf(ctx, t, fresh), schemaOf(ctx, t, seeded)
	if want == "" || got != want {
		t.Errorf("seeded schema differs from a fresh migration:\n got %s\nwant %s", got, want)
	}
}

// Each store Open returns is its own file, so tests that run at once never
// see each other's records.
func TestOpenGivesEachTestItsOwnStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := Open(t), Open(t)
	if _, err := a.CreateRun(ctx, store.Run{Epic: "A", StartedBy: "n", State: "running"}); err != nil {
		t.Fatal(err)
	}
	runs, err := b.AllRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 0 {
		t.Errorf("a second store sees %d runs from the first, want none", len(runs))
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
