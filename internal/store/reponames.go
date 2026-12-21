package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// respellRepo rewrites every table holding a repo name to the spelling
// bound to ?1. Those whose key holds the repo are rewritten OR IGNORE: a
// row already in GitHub's spelling stands, rather than failing the rewrite.
var respellRepo = []string{
	`UPDATE runs SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE run_repos SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE tickets SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE OR IGNORE surfaces SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE leases SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE OR IGNORE contracts SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE OR IGNORE contract_versions SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE OR IGNORE ticket_surfaces SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE contract_pauses SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE OR IGNORE migration_ids SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
	`UPDATE contract_changes SET repo = ?1 WHERE repo = ?1 COLLATE NOCASE AND repo <> ?1`,
}

// SetRepoName records name as the repo's spelling, as GitHub returns it,
// and rewrites every row naming the repo in another case to it, in one
// transaction, so the repo is held in one case from now on whatever order
// its spellings arrived in. Foreign keys are checked at commit,
// once a run's surfaces and the rows naming them agree again.
func (s *Store) SetRepoName(ctx context.Context, name string) error {
	what := "keep GitHub's spelling " + name
	if strings.TrimSpace(name) == "" {
		return errors.New("keep GitHub's spelling of a repo: a name is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO repo_names (key, name) VALUES (lower(?1), ?1)
		ON CONFLICT (key) DO UPDATE SET name = excluded.name`, name); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for _, q := range respellRepo {
		if _, err := tx.ExecContext(ctx, q, name); err != nil {
			return fmt.Errorf("%s: %s: %w", what, q, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
