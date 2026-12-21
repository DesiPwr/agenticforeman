package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrExists is returned, wrapped, when a record with that name is already
// kept.
var ErrExists = errors.New("already exists")

// ErrStale is returned, wrapped, when a record changed since the version a
// change was worked out from.
var ErrStale = errors.New("changed since it was read")

// Project is a named set of run options, kept across runs. Options is the
// API's run options as JSON, which the store keeps as they are. Unlike every
// other record it belongs to no run: runs start from it. Version is 1 when
// created and one more with each update.
type Project struct {
	Name      string
	Pack      string
	Options   string
	CreatedAt time.Time
	UpdatedAt time.Time
	UpdatedBy string
	Version   int64
}

const projectColumns = `name, pack, options, created_at, updated_at, updated_by, version`

// CreateProject keeps a new project, or returns an error wrapping ErrExists
// when one has its name.
func (s *Store) CreateProject(ctx context.Context, p Project) (Project, error) {
	now := s.now().UTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO projects (name, pack, options, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (name) DO NOTHING`, p.Name, p.Pack, p.Options, now.Format(timeLayout), now.Format(timeLayout))
	if err != nil {
		return Project{}, fmt.Errorf("create project %s: %w", p.Name, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Project{}, errors.Join(fmt.Errorf("create project %s: %w", p.Name, ErrExists), err)
	}
	p.CreatedAt, p.UpdatedAt, p.UpdatedBy, p.Version = now, now, "", 1
	return p, nil
}

// GetProject returns the named project, or an error wrapping ErrNotFound.
func (s *Store) GetProject(ctx context.Context, name string) (Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE name = ?`, name))
	if err != nil {
		return Project{}, notFound(err, "get project "+name)
	}
	return p, nil
}

// ListProjects returns every project by name.
func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	return queryAll(ctx, s.db, "list projects", scanProject, `SELECT `+projectColumns+` FROM projects ORDER BY name`)
}

// UpdateProject replaces a project's pack and options, as by, when it is
// still at version, and records changes (what changed, as JSON) in its
// history, in one transaction; it returns the project at its next version.
// A project changed since version returns an error wrapping ErrStale and
// keeps nothing, so a change worked out from a stale read never undoes
// another.
func (s *Store) UpdateProject(ctx context.Context, name string, version int64, pack, options, by, changes string) (Project, error) {
	what := fmt.Sprintf("update project %s at version %d", name, version)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	stamp := s.stamp()
	res, err := tx.ExecContext(ctx, `UPDATE projects SET pack = ?, options = ?, updated_at = ?, updated_by = ?, version = version + 1
		WHERE name = ? AND version = ?`, pack, options, stamp, by, name, version)
	if err != nil {
		return Project{}, fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return Project{}, errors.Join(staleOrMissing(ctx, tx, what, name), err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO project_changes (project, changed_by, changes, created_at) VALUES (?, ?, ?, ?)`,
		name, by, changes, stamp); err != nil {
		return Project{}, fmt.Errorf("%s: record the change: %w", what, err)
	}
	p, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE name = ?`, name))
	if err != nil {
		return Project{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return Project{}, fmt.Errorf("%s: %w", what, err)
	}
	return p, nil
}

// DeleteProject removes a project and its history in one transaction, or
// returns an error wrapping ErrNotFound when none has its name. No other
// table refers to it by key, so a name removed can be kept again afresh.
func (s *Store) DeleteProject(ctx context.Context, name string) error {
	what := "delete project " + name
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_changes WHERE project = ?`, name); err != nil {
		return fmt.Errorf("%s: its history: %w", what, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(fmt.Errorf("%s: %w", what, ErrNotFound), err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// staleOrMissing says why an update at a version changed no row.
func staleOrMissing(ctx context.Context, tx *sql.Tx, what, name string) error {
	var now int64
	if err := tx.QueryRowContext(ctx, `SELECT version FROM projects WHERE name = ?`, name).Scan(&now); err != nil {
		return notFound(err, what)
	}
	return fmt.Errorf("%s: it is at version %d: %w", what, now, ErrStale)
}

// ProjectChange is one kept change of a project's options: who made it and
// what it changed, as JSON the caller wrote.
type ProjectChange struct {
	ID        int64
	Project   string
	By        string
	Changes   string
	CreatedAt time.Time
}

// ListProjectChanges returns a project's changes oldest first, or an error
// wrapping ErrNotFound when there is no such project.
func (s *Store) ListProjectChanges(ctx context.Context, name string) ([]ProjectChange, error) {
	if _, err := s.GetProject(ctx, name); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, "list changes of project "+name, scanProjectChange,
		`SELECT id, project, changed_by, changes, created_at FROM project_changes WHERE project = ? ORDER BY id`, name)
}

func scanProjectChange(sc scanner) (ProjectChange, error) {
	var c ProjectChange
	var at string
	if err := sc.Scan(&c.ID, &c.Project, &c.By, &c.Changes, &at); err != nil {
		return ProjectChange{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	c.CreatedAt, err = parseTime(at)
	return c, err
}

func scanProject(sc scanner) (Project, error) {
	var p Project
	var created, updated string
	if err := sc.Scan(&p.Name, &p.Pack, &p.Options, &created, &updated, &p.UpdatedBy, &p.Version); err != nil {
		return Project{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return Project{}, err
	}
	p.UpdatedAt, err = parseTime(updated)
	return p, err
}
