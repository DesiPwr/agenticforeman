package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// IntakeDoc is one version of a requirements document taken in for an
// epic. Like projects it belongs to no run: runs and tickets trace to its
// clauses. Clauses is how many it was split into. DeltaFrom is the version
// a delta compared it with, empty when it was taken in whole. ReviewedAt is
// when review's questions were kept, zero until then. Stage is what its
// agents last started (reviewing, drafting) or failed at, StageAt when,
// and StageError why it failed; empty when they are not at work. Repo is
// the folder it is reviewed and drafted against, empty until one is given.
type IntakeDoc struct {
	ID         int64
	Name       string
	Version    string
	Epic       string
	Format     string
	Text       string
	By         string
	Clauses    int
	DeltaFrom  string
	CreatedAt  time.Time
	ReviewedAt time.Time
	Stage      string
	StageAt    time.Time
	StageError string
	Repo       string
}

// IntakeClause is one clause of a document, with its id across documents,
// such as prd-billing@v1.3#4.2.1.s2.
type IntakeClause struct {
	ID          string
	Requirement string
	Sentence    int
	Label       string
	Text        string
}

const intakeColumns = `id, name, version, epic, format, text, created_by, created_at,
	(SELECT COUNT(*) FROM intake_clauses WHERE doc_id = intake_docs.id), delta_from, reviewed_at,
	stage, stage_at, stage_error, repo`

// CreateIntake keeps a document and its clauses, in document order, in one
// transaction. A document whose name and version are kept already returns
// an error wrapping ErrExists that names the intake holding them.
func (s *Store) CreateIntake(ctx context.Context, d IntakeDoc, clauses []IntakeClause) (IntakeDoc, error) {
	return s.inIntakeTx(ctx, d, func(tx *sql.Tx) (IntakeDoc, error) { return s.insertIntake(ctx, tx, d, clauses) })
}

// inIntakeTx runs do in one transaction, committing what it returns.
func (s *Store) inIntakeTx(ctx context.Context, d IntakeDoc, do func(tx *sql.Tx) (IntakeDoc, error)) (IntakeDoc, error) {
	what := fmt.Sprintf("take in %s v%s", d.Name, d.Version)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntakeDoc{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	d, err = do(tx)
	if err != nil {
		return IntakeDoc{}, err
	}
	if err := tx.Commit(); err != nil {
		return IntakeDoc{}, fmt.Errorf("%s: %w", what, err)
	}
	return d, nil
}

// insertIntake adds the document and its clauses in tx.
func (s *Store) insertIntake(ctx context.Context, tx *sql.Tx, d IntakeDoc, clauses []IntakeClause) (IntakeDoc, error) {
	what := fmt.Sprintf("take in %s v%s", d.Name, d.Version)
	stamp := s.stamp()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO intake_docs (name, version, epic, format, text, created_by, created_at, delta_from, repo)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (name, version) DO NOTHING`,
		d.Name, d.Version, d.Epic, d.Format, d.Text, d.By, stamp, d.DeltaFrom, d.Repo)
	if err != nil {
		return IntakeDoc{}, fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return IntakeDoc{}, errors.Join(s.taken(ctx, tx, d), err)
	}
	if d.ID, err = res.LastInsertId(); err != nil {
		return IntakeDoc{}, fmt.Errorf("%s: read id: %w", what, err)
	}
	for i, c := range clauses {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO intake_clauses (doc_id, seq, clause_id, requirement, sentence, label, text) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			d.ID, i+1, c.ID, c.Requirement, c.Sentence, c.Label, c.Text); err != nil {
			return IntakeDoc{}, fmt.Errorf("%s: clause %s: %w", what, c.ID, err)
		}
	}
	d.Clauses = len(clauses)
	d.CreatedAt, err = parseTime(stamp)
	return d, err
}

// taken is the error for a document version already kept, naming which
// intake has it.
func (s *Store) taken(ctx context.Context, tx *sql.Tx, d IntakeDoc) error {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM intake_docs WHERE name = ? AND version = ?`, d.Name, d.Version).Scan(&id); err != nil {
		return fmt.Errorf("take in %s v%s: %w", d.Name, d.Version, err)
	}
	return fmt.Errorf("%s v%s is already taken in as intake %d: %w", d.Name, d.Version, id, ErrExists)
}

// GetIntake returns one document, or an error wrapping ErrNotFound.
func (s *Store) GetIntake(ctx context.Context, id int64) (IntakeDoc, error) {
	d, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeColumns+` FROM intake_docs WHERE id = ?`, id))
	if err != nil {
		return IntakeDoc{}, notFound(err, fmt.Sprintf("get intake %d", id))
	}
	return d, nil
}

// SetIntakeRepo records the repo an intake is reviewed and drafted
// against, replacing any before. An unknown intake wraps ErrNotFound.
func (s *Store) SetIntakeRepo(ctx context.Context, id int64, repo string) error {
	what := fmt.Sprintf("record intake %d's repo", id)
	res, err := s.db.ExecContext(ctx, `UPDATE intake_docs SET repo = ? WHERE id = ?`, repo, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(fmt.Errorf("%s: %w", what, ErrNotFound), err)
	}
	return nil
}

// ListIntakes returns every document, newest first.
func (s *Store) ListIntakes(ctx context.Context) ([]IntakeDoc, error) {
	return queryAll(ctx, s.db, "list intakes", scanIntake, `SELECT `+intakeColumns+` FROM intake_docs ORDER BY id DESC`)
}

// IntakeClauses returns a document's clauses in document order, or an
// error wrapping ErrNotFound when there is no such document.
func (s *Store) IntakeClauses(ctx context.Context, id int64) ([]IntakeClause, error) {
	if _, err := s.GetIntake(ctx, id); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, fmt.Sprintf("list intake %d's clauses", id), scanIntakeClause,
		`SELECT clause_id, requirement, sentence, label, text FROM intake_clauses WHERE doc_id = ? ORDER BY seq`, id)
}

func scanIntake(sc scanner) (IntakeDoc, error) {
	var d IntakeDoc
	var created, reviewed, staged string
	if err := sc.Scan(&d.ID, &d.Name, &d.Version, &d.Epic, &d.Format, &d.Text, &d.By, &created, &d.Clauses, &d.DeltaFrom, &reviewed,
		&d.Stage, &staged, &d.StageError, &d.Repo); err != nil {
		return IntakeDoc{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if d.CreatedAt, err = parseTime(created); err != nil {
		return IntakeDoc{}, err
	}
	if d.ReviewedAt, err = parseOptionalTime(reviewed); err != nil {
		return IntakeDoc{}, err
	}
	d.StageAt, err = parseOptionalTime(staged)
	return d, err
}

func scanIntakeClause(sc scanner) (IntakeClause, error) {
	var c IntakeClause
	err := sc.Scan(&c.ID, &c.Requirement, &c.Sentence, &c.Label, &c.Text)
	return c, err //nolint:wrapcheck // queryAll wraps
}
