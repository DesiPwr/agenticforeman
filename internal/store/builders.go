package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"time"
)

// ErrBuilderRunning is returned, wrapped in a *BuilderHeldError, when a
// ticket already has a builder running.
var ErrBuilderRunning = errors.New("the ticket already has a builder running")

// Builder is the builder a ticket has running now. Holder is the token its
// taker frees it with, so a builder never frees another's. Session and PID
// are filled in once the runtime names them; Dir is the worktree it runs in.
// Conductor is the afm process that took it, this one unless set, so a
// restart can tell a builder of a live afm from one an earlier afm left.
type Builder struct {
	TicketKey string
	Holder    string
	RunID     int64
	Session   string
	Dir       string
	PID       int
	Conductor int
	StartedAt time.Time
}

// BuilderHeldError is a refused TakeBuilder, naming the builder that runs.
type BuilderHeldError struct {
	Running Builder
}

func (e *BuilderHeldError) Error() string {
	return fmt.Sprintf("%s already has a builder running (session %q, since %s)",
		e.Running.TicketKey, e.Running.Session, e.Running.StartedAt.Format(time.RFC3339))
}

func (e *BuilderHeldError) Unwrap() error { return ErrBuilderRunning }

// TakeBuilder records b as its ticket's running builder and returns it with
// its holder token. A ticket with one running already is refused with a
// *BuilderHeldError naming it; one insert decides, so of concurrent takers
// exactly one wins. The run must exist.
func (s *Store) TakeBuilder(ctx context.Context, b Builder) (Builder, error) {
	b.Holder, b.Conductor, b.StartedAt = rand.Text(), cmp.Or(b.Conductor, os.Getpid()), s.now().UTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO builders (ticket_key, holder, run_id, session, dir, pid, conductor, started_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (ticket_key) DO NOTHING`,
		b.TicketKey, b.Holder, b.RunID, b.Session, b.Dir, b.PID, b.Conductor, b.StartedAt.Format(timeLayout))
	if err != nil {
		return Builder{}, fmt.Errorf("take the builder of %s: %w", b.TicketKey, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Builder{}, fmt.Errorf("take the builder of %s: %w", b.TicketKey, err)
	}
	if n == 1 {
		return b, nil
	}
	running, err := s.GetBuilder(ctx, b.TicketKey)
	if err != nil {
		// Freed between the insert and the read: still refused, as the
		// taker that held it was running when this one asked.
		running = Builder{TicketKey: b.TicketKey}
	}
	return Builder{}, &BuilderHeldError{Running: running}
}

// UpdateBuilder records the running builder's session and process once the
// runtime names them; an empty session or zero pid leaves that field as it
// was. Another holder's update changes nothing.
func (s *Store) UpdateBuilder(ctx context.Context, ticket, holder, session string, pid int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE builders SET session = CASE WHEN ?3 = '' THEN session ELSE ?3 END,
			pid = CASE WHEN ?4 = 0 THEN pid ELSE ?4 END
		 WHERE ticket_key = ?1 AND holder = ?2`, ticket, holder, session, pid)
	if err != nil {
		return fmt.Errorf("update the builder of %s: %w", ticket, err)
	}
	return nil
}

// ReleaseBuilder frees the ticket's builder if holder still holds it.
func (s *Store) ReleaseBuilder(ctx context.Context, ticket, holder string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM builders WHERE ticket_key = ? AND holder = ?`, ticket, holder); err != nil {
		return fmt.Errorf("release the builder of %s: %w", ticket, err)
	}
	return nil
}

const builderColumns = `ticket_key, holder, run_id, session, dir, pid, conductor, started_at`

// GetBuilder returns the ticket's running builder, or an error wrapping
// ErrNotFound when it has none.
func (s *Store) GetBuilder(ctx context.Context, ticket string) (Builder, error) {
	b, err := scanBuilder(s.db.QueryRowContext(ctx, `SELECT `+builderColumns+` FROM builders WHERE ticket_key = ?`, ticket))
	if err != nil {
		return Builder{}, notFound(err, "get the builder of "+ticket)
	}
	return b, nil
}

// ListBuilders returns every running builder recorded, in the order they
// started.
func (s *Store) ListBuilders(ctx context.Context) ([]Builder, error) {
	return queryAll(ctx, s.db, "list running builders", scanBuilder,
		`SELECT `+builderColumns+` FROM builders ORDER BY started_at, rowid`)
}

func scanBuilder(sc scanner) (Builder, error) {
	var b Builder
	var started string
	if err := sc.Scan(&b.TicketKey, &b.Holder, &b.RunID, &b.Session, &b.Dir, &b.PID, &b.Conductor, &started); err != nil {
		return Builder{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	b.StartedAt, err = parseTime(started)
	return b, err
}
