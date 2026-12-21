package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// IntakeFollow is a requirements document afm follows in a git repository:
// Path is the file in a working copy, Repo the target repo its review
// reads. ReadAt is when its repository was last read, CheckedAt when that
// was last tried, and Error why the last try failed. Unversioned is the
// version the document still states when its text changed without a new
// one; empty otherwise.
type IntakeFollow struct {
	ID          int64
	Path        string
	Name        string
	Epic        string
	Format      string
	Repo        string
	By          string
	CreatedAt   time.Time
	ReadAt      time.Time
	CheckedAt   time.Time
	Error       string
	Unversioned string
	// AutoApply applies a new version's changes without asking a person.
	// StoppedAt is when following stopped, with StopReason; zero while
	// it follows.
	AutoApply  bool
	StoppedAt  time.Time
	StopReason string
	// Existing says the epic's tickets existed before afm: its first
	// version is taken in as their baseline, neither reviewed nor drafted.
	Existing bool
}

// FollowRead is how one read of a followed document went: Error when it
// failed, else Unversioned as IntakeFollow has it.
type FollowRead struct {
	Error       string
	Unversioned string
}

// FollowNews is a new version a read of a followed document took in.
type FollowNews struct {
	ID        int64
	FollowID  int64
	IntakeID  int64
	CreatedAt time.Time
}

const followColumns = `id, path, name, epic, format, repo, created_by, created_at, read_at, checked_at, error, unversioned, auto_apply, stopped_at, stop_reason, existing`

// CreateFollow starts following a document. A document of that name
// followed already wraps ErrExists.
func (s *Store) CreateFollow(ctx context.Context, f IntakeFollow) (IntakeFollow, error) {
	what := fmt.Sprintf("follow %s", f.Name)
	stamp := s.stamp()
	res, err := s.db.ExecContext(ctx, `INSERT INTO intake_follows (path, name, epic, format, repo, created_by, created_at, existing)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (name) DO NOTHING`, f.Path, f.Name, f.Epic, f.Format, f.Repo, f.By, stamp, f.Existing)
	if err != nil {
		return IntakeFollow{}, fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return IntakeFollow{}, fmt.Errorf("%s: it is followed already: %w", what, ErrExists)
	}
	if f.ID, err = res.LastInsertId(); err != nil {
		return IntakeFollow{}, fmt.Errorf("%s: read id: %w", what, err)
	}
	f.CreatedAt, err = parseTime(stamp)
	return f, err
}

// ListFollows returns every followed document, first followed first.
func (s *Store) ListFollows(ctx context.Context) ([]IntakeFollow, error) {
	return queryAll(ctx, s.db, "list followed documents", scanFollow, `SELECT `+followColumns+` FROM intake_follows ORDER BY id`)
}

// RecordFollowRead records a read of a followed document. A failed one
// keeps when the repository was last read and what it found; an unknown
// follow wraps ErrNotFound.
func (s *Store) RecordFollowRead(ctx context.Context, id int64, r FollowRead) error {
	what := fmt.Sprintf("record a read of followed document %d", id)
	stamp := s.stamp()
	query := `UPDATE intake_follows SET checked_at = ?, read_at = ?, error = '', unversioned = ? WHERE id = ?`
	args := []any{stamp, stamp, r.Unversioned, id}
	if strings.TrimSpace(r.Error) != "" {
		query, args = `UPDATE intake_follows SET checked_at = ?, error = ? WHERE id = ?`, []any{stamp, r.Error, id}
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return nil
}

// AddFollowNews records that a read of a followed document took in intake
// intakeID.
func (s *Store) AddFollowNews(ctx context.Context, followID, intakeID int64) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO intake_follow_news (follow_id, doc_id, created_at) VALUES (?, ?, ?)`,
		followID, intakeID, s.stamp()); err != nil {
		return fmt.Errorf("record intake %d of followed document %d: %w", intakeID, followID, err)
	}
	return nil
}

// FollowNews returns every new version reads took in, oldest first.
func (s *Store) FollowNews(ctx context.Context) ([]FollowNews, error) {
	return queryAll(ctx, s.db, "list followed documents' new versions", scanFollowNews,
		`SELECT id, follow_id, doc_id, created_at FROM intake_follow_news ORDER BY id`)
}

// LatestIntake is the version of a document taken in last, or an error
// wrapping ErrNotFound when none is.
func (s *Store) LatestIntake(ctx context.Context, name string) (IntakeDoc, error) {
	d, err := scanIntake(s.db.QueryRowContext(ctx,
		`SELECT `+intakeColumns+` FROM intake_docs WHERE name = ? ORDER BY id DESC LIMIT 1`, name))
	if err != nil {
		return IntakeDoc{}, notFound(err, fmt.Sprintf("get the latest version of %s", name))
	}
	return d, nil
}

func scanFollow(sc scanner) (IntakeFollow, error) {
	var f IntakeFollow
	var created, read, checked, stopped string
	if err := sc.Scan(&f.ID, &f.Path, &f.Name, &f.Epic, &f.Format, &f.Repo, &f.By, &created, &read, &checked,
		&f.Error, &f.Unversioned, &f.AutoApply, &stopped, &f.StopReason, &f.Existing); err != nil {
		return IntakeFollow{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if f.CreatedAt, err = parseTime(created); err != nil {
		return IntakeFollow{}, err
	}
	if f.ReadAt, err = parseOptionalTime(read); err != nil {
		return IntakeFollow{}, err
	}
	if f.CheckedAt, err = parseOptionalTime(checked); err != nil {
		return IntakeFollow{}, err
	}
	f.StoppedAt, err = parseOptionalTime(stopped)
	return f, err
}

func scanFollowNews(sc scanner) (FollowNews, error) {
	var n FollowNews
	var created string
	if err := sc.Scan(&n.ID, &n.FollowID, &n.IntakeID, &created); err != nil {
		return FollowNews{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	n.CreatedAt, err = parseTime(created)
	return n, err
}
