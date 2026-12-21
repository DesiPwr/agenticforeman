package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDecisionKeepsItsKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	tests := []struct{ kind, want string }{
		{DecisionLease, DecisionLease},
		{DecisionContract, DecisionContract},
		{DecisionChange, DecisionChange},
		{DecisionStall, DecisionStall},
		{DecisionSchema, DecisionSchema},
		{DecisionPlan, DecisionPlan},
		// A decision recorded with no kind, as the hub's decide tool makes
		// one, is kept as other.
		{"", DecisionOther},
	}
	for _, tt := range tests {
		d, err := s.RecordDecision(ctx, Decision{RunID: run.ID, Kind: tt.kind, Question: "q " + tt.kind, Answer: "a", Tickets: []string{}})
		if err != nil {
			t.Fatalf("RecordDecision(%q): %v", tt.kind, err)
		}
		if d.Kind != tt.want {
			t.Errorf("RecordDecision(%q) kind = %q, want %q", tt.kind, d.Kind, tt.want)
		}
	}
	ds, err := s.ListDecisions(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		if ds[i].Kind != tt.want {
			t.Errorf("ListDecisions[%d] kind = %q, want %q", i, ds[i].Kind, tt.want)
		}
	}
}

// Decisions recorded before kinds were kept get theirs from the question
// the conductor wrote, so an older run's Decisions page can be filtered too.
func TestMigrationGivesOldDecisionsTheirKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, before := storeBeforeKinds(t, path)
	questions := map[string]string{
		"Grant or refuse DEV-3's claim on api.users (request 4)?":                        DecisionLease,
		"Freeze or refuse the api.users contract v1 proposed by builder-DEV-3?":          DecisionContract,
		"Accept or refuse DEV-3's request 2 to change the api.users contract v1?":        DecisionChange,
		"DEV-3 stalled. Retry it with a new builder, split it, or hold it for a person?": DecisionStall,
		"May DEV-3 push its change to db/migrations/0004.sql?":                           DecisionSchema,
		"Which shared surfaces does this repo have for these tickets?":                   DecisionPlan,
		"Should billing use one table?":                                                  DecisionOther,
	}
	stmts := `INSERT INTO runs (epic, started_by, state, started_at) VALUES ('E', 'n', 'running', '2026-11-28T00:00:00Z');`
	if _, err := db.ExecContext(ctx, stmts); err != nil {
		t.Fatal(err)
	}
	for q := range questions {
		if _, err := db.ExecContext(ctx, `INSERT INTO decisions (run_id, question, answer, reason, tickets, created_at) VALUES (1, ?, 'a', 'r', '[]', '2026-11-28T00:00:00Z')`, q); err != nil {
			t.Fatal(err)
		}
	}
	// PRAGMA takes no bound parameters; before is an int the test controls.
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", before)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ds, err := s.ListDecisions(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != len(questions) {
		t.Fatalf("%d decisions, want %d", len(ds), len(questions))
	}
	for _, d := range ds {
		if want := questions[d.Question]; d.Kind != want {
			t.Errorf("%q kind = %q, want %q", d.Question, d.Kind, want)
		}
	}
}

// storeBeforeKinds makes a store at path with every migration before the
// decisions kind one, and returns it with its schema version: the ones
// before it are a store from before kinds were kept.
func storeBeforeKinds(t *testing.T, path string) (*sql.DB, int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	before := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "ALTER TABLE decisions ADD COLUMN kind") })
	if before < 0 {
		t.Fatal("no migration adds the decisions kind")
	}
	for i := range before {
		if _, err := db.ExecContext(context.Background(), migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	return db, before
}
