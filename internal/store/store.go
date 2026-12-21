// Package store is the hub: afm's own records (runs, tickets, agent sessions,
// and the coordination records agents share: messages, tasks, surfaces,
// leases, contracts, decisions and events) in one SQLite file on the
// operator's machine. Every record carries its run id, and every query takes
// one, so a run never sees another run's records.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	// Pure-Go SQLite driver: no C toolchain needed to build or cross-compile afm.
	_ "modernc.org/sqlite"
)

// ErrNotFound is returned, wrapped, when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// Pragmas are set per connection, so every pooled connection enforces foreign
// keys and waits on a lock instead of failing at once. Transactions begin
// IMMEDIATE: one that read first and then wrote after another process
// committed would fail at once with "database is locked", which the busy
// timeout cannot wait out. The conductor and every agent's hub write at once.
const pragmas = "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"

// timeLayout keeps stored times sortable as text and exact to the nanosecond.
const timeLayout = time.RFC3339Nano

// Store is a handle on the SQLite file. It is safe for concurrent use.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens the SQLite file at path, creating it if needed, and brings its
// schema up to date.
func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	return &Store{db: db, now: func() time.Time { return time.Now().UTC() }}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close store: %w", err)
	}
	return nil
}

func (s *Store) stamp() string {
	return s.now().UTC().Format(timeLayout)
}

func parseTime(v string) (time.Time, error) {
	t, err := time.Parse(timeLayout, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse stored time %q: %w", v, err)
	}
	return t, nil
}

// notFound turns sql.ErrNoRows into ErrNotFound so callers need not know the
// store is SQL underneath.
func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return fmt.Errorf("%s: %w", what, err)
}
