package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// A store holding a run's decision before migration 32 keeps it, answer and
// all, once person_decisions is rebuilt.
func TestMigration32KeepsEveryDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations[:31] {
		if _, err := db.ExecContext(ctx, m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", 31)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO runs (id, repo, epic, started_by, state, started_at) VALUES (4, 'r', 'DEV-1', 'ann', 'done', '2026-11-30T00:00:00Z')`); err != nil {
		t.Fatalf("insert a run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO person_decisions (id, run_id, asker, question, tickets, hold, options, recommended, reason, state,
		answer, answered_by, answered_at, created_at, applied_at)
		VALUES (7, 4, 'architect', 'Which?', '["DEV-2"]', '[]', '["a","b"]', 1, 'r', 'answered', 2, 'ann', '2026-11-30T01:00:00Z',
		'2026-11-30T00:30:00Z', '2026-11-30T02:00:00Z')`); err != nil {
		t.Fatalf("insert a decision: %v", err)
	}
	_ = db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	d, err := s.PersonDecisionByID(ctx, 7)
	if err != nil {
		t.Fatalf("PersonDecisionByID: %v", err)
	}
	if d.RunID != 4 || d.IntakeID != 0 || d.Answer != 2 || d.AnsweredBy != "ann" || d.AppliedAt.IsZero() || len(d.Clauses) != 0 {
		t.Errorf("decision after migration = %+v", d)
	}
}
