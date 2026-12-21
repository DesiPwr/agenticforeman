package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// A surface is one of a repo's, so its identity in a run is (repo, name):
// two repos may each have a migrations surface. The store's calls that take
// a surface take a reference to it: repo:name, or the name alone when only
// one of the run's repos has a surface of that name.

// SurfaceRef is the reference naming repo's surface name: repo:name, or the
// name alone for a surface with no repo.
func SurfaceRef(repo, name string) string {
	if repo == "" {
		return name
	}
	return repo + ":" + name
}

// rowsQuerier is the part of *sql.DB and *sql.Tx a read of many rows needs.
type rowsQuerier interface {
	querier
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// resolveSurface returns the repo and name ref names in a run. A ref
// starting with one of the run's repos and a colon is that repo's surface.
// A name alone is prefer's surface when prefer has one, else the one repo's
// that has it; a name more than one repo has, none of them prefer, is
// refused. A name no repo has resolves to prefer, or the run's repo, so a
// write naming it is refused by the schema as before.
func resolveSurface(ctx context.Context, q rowsQuerier, runID int64, ref, prefer string) (string, string, error) {
	repo, name, ok, err := qualified(ctx, q, runID, ref)
	if err != nil || ok {
		return repo, name, err
	}
	repos, err := reposWith(ctx, q, runID, ref)
	if err != nil {
		return "", "", err
	}
	if slices.Contains(repos, prefer) {
		return prefer, ref, nil
	}
	switch len(repos) {
	case 1:
		return repos[0], ref, nil
	case 0:
		if prefer != "" {
			return prefer, ref, nil
		}
		var repo string
		if err := q.QueryRowContext(ctx, `SELECT repo FROM runs WHERE id = ?`, runID).Scan(&repo); err != nil {
			return "", "", notFound(err, fmt.Sprintf("surface %s in run %d", ref, runID))
		}
		return repo, ref, nil
	}
	return "", "", fmt.Errorf("surface %s in run %d: %d repos have it (%s): name it as repo:name",
		ref, runID, len(repos), strings.Join(repos, ", "))
}

// qualified splits a ref of the form repo:name when repo is one of the
// run's repos, and reports whether it was.
func qualified(ctx context.Context, q querier, runID int64, ref string) (string, string, bool, error) {
	repo, name, ok := strings.Cut(ref, ":")
	if !ok {
		return "", "", false, nil
	}
	repo, err := canonRepo(ctx, q, repo)
	if err != nil {
		return "", "", false, fmt.Errorf("surface %s in run %d: %w", ref, runID, err)
	}
	var held bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM (`+heldReposSQL+`) WHERE repo = ? COLLATE NOCASE)
		OR EXISTS (SELECT 1 FROM surfaces WHERE run_id = ? AND repo = ? COLLATE NOCASE)`, runID, runID, repo, runID, repo).Scan(&held)
	if err != nil {
		return "", "", false, fmt.Errorf("surface %s in run %d: %w", ref, runID, err)
	}
	return repo, name, held, nil
}

// reposWith are the repos of the run that have a surface named name.
func reposWith(ctx context.Context, q rowsQuerier, runID int64, name string) ([]string, error) {
	what := fmt.Sprintf("surface %s in run %d", name, runID)
	rows, err := q.QueryContext(ctx, `SELECT repo FROM surfaces WHERE run_id = ? AND name = ? ORDER BY repo`, runID, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var repos []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		repos = append(repos, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return repos, nil
}

// TicketRepo is the repo key is built in in a run: its saved row's, or the
// run's repo when the run has no row for it. A run that does not exist
// wraps ErrNotFound.
func (s *Store) TicketRepo(ctx context.Context, runID int64, key string) (string, error) {
	return ticketRepo(ctx, s.db, runID, key)
}

// SurfaceRepo is the repo of the surface ref names in a run, resolved as
// the store's other calls resolve it.
func (s *Store) SurfaceRepo(ctx context.Context, runID int64, ref string) (string, error) {
	repo, _, err := resolveSurface(ctx, s.db, runID, ref, "")
	return repo, err
}

// MultiRepo reports whether a run holds more than one repo, when its
// surfaces are shown as repo:name.
func (s *Store) MultiRepo(ctx context.Context, runID int64) (bool, error) {
	return multiRepo(ctx, s.db, runID)
}

func multiRepo(ctx context.Context, q querier, runID int64) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+heldReposSQL+`) WHERE repo <> ''`, runID, runID).Scan(&n); err != nil {
		return false, fmt.Errorf("repos of run %d: %w", runID, err)
	}
	return n > 1, nil
}

// ShowSurface is how a run's surface is shown: repo:name when the run holds
// more than one repo, else its name alone, as before runs held several.
func (s *Store) ShowSurface(ctx context.Context, runID int64, repo, name string) (string, error) {
	multi, err := s.MultiRepo(ctx, runID)
	if err != nil {
		return "", err
	}
	return ShowSurface(multi, repo, name), nil
}

// ShowSurface is a surface as shown in a run holding more than one repo
// (multi) or one.
func ShowSurface(multi bool, repo, name string) string {
	if !multi {
		return name
	}
	return SurfaceRef(repo, name)
}

// showSurfaceSQL is the SQL for a surface shown in a run, its repo and name
// columns given; it takes the run id twice.
func showSurfaceSQL(repo, name string) string {
	return `CASE WHEN (SELECT COUNT(*) FROM (` + heldReposSQL + `) WHERE repo <> '') > 1 AND ` + repo + ` <> ''
		THEN ` + repo + ` || ':' || ` + name + ` ELSE ` + name + ` END`
}
