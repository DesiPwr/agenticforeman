package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// How a run ended, beside its state: finished with every ticket done,
// stalled with a ticket stalled, on an afm error, or stopped otherwise (by
// a person, at shutdown, or with tickets held).
const (
	RunEndFinished = "finished"
	RunEndStalled  = "stalled"
	RunEndError    = "error"
	RunEndStopped  = "stopped"
)

// ReleaseTrial is how the server's current release has done since it took
// it: runs that finished, and runs that ended stalled or on an afm error.
type ReleaseTrial struct {
	Version  string
	Since    time.Time
	Finished int
	Failed   int
}

// TakeRelease records that the server runs version from now, unless it
// already ran it last: a restart on the same release keeps when it was
// taken.
func (s *Store) TakeRelease(ctx context.Context, version string) error {
	var last string
	err := s.db.QueryRowContext(ctx, `SELECT version FROM release_takes ORDER BY id DESC LIMIT 1`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("take release %s: %w", version, err)
	}
	if err == nil && last == version {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO release_takes (version, taken_at) VALUES (?, ?)`, version, s.stamp()); err != nil {
		return fmt.Errorf("take release %s: %w", version, err)
	}
	return nil
}

// EndRun records run id's end state, when it ended and how, or returns an
// error wrapping ErrNotFound.
func (s *Store) EndRun(ctx context.Context, id int64, state, how string) error {
	return execOne(ctx, s.db, fmt.Sprintf("end run %d", id),
		`UPDATE runs SET state = ?, ended_at = ?, ended_how = ? WHERE id = ?`, state, s.stamp(), how, id)
}

// ReleaseTrial reads how the release the server took last has done, or an
// error wrapping ErrNotFound when it has recorded none. Stored times do not
// sort as text, so the runs' ends are compared here.
func (s *Store) ReleaseTrial(ctx context.Context) (ReleaseTrial, error) {
	var tr ReleaseTrial
	var taken string
	err := s.db.QueryRowContext(ctx, `SELECT version, taken_at FROM release_takes ORDER BY id DESC LIMIT 1`).Scan(&tr.Version, &taken)
	if err != nil {
		return ReleaseTrial{}, notFound(err, "read the current release")
	}
	if tr.Since, err = parseTime(taken); err != nil {
		return ReleaseTrial{}, fmt.Errorf("read the current release: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ended_at, ended_how FROM runs WHERE ended_at <> ''`)
	if err != nil {
		return ReleaseTrial{}, fmt.Errorf("read run ends: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var at, how string
		if err := rows.Scan(&at, &how); err != nil {
			return ReleaseTrial{}, fmt.Errorf("read run ends: %w", err)
		}
		ended, err := parseTime(at)
		if err != nil {
			return ReleaseTrial{}, fmt.Errorf("read run ends: %w", err)
		}
		if ended.Before(tr.Since) {
			continue
		}
		switch how {
		case RunEndFinished:
			tr.Finished++
		case RunEndStalled, RunEndError:
			tr.Failed++
		}
	}
	if err := rows.Err(); err != nil {
		return ReleaseTrial{}, fmt.Errorf("read run ends: %w", err)
	}
	return tr, nil
}
