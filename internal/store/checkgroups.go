package store

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"
)

// CheckGroup is the process group of a check afm runs on the host. Dir is
// where it runs; Conductor is the afm process that started it, this one
// unless set, so a restart can tell a check of a live afm from one an
// earlier afm left.
type CheckGroup struct {
	PGID      int
	RunID     int64
	Dir       string
	Conductor int
	StartedAt time.Time
}

// AddCheckGroup records g as running. A record of the same group left by
// an earlier afm is replaced: the system gives a group id to one group at
// a time, so that group has ended. The run must exist.
func (s *Store) AddCheckGroup(ctx context.Context, g CheckGroup) (CheckGroup, error) {
	g.Conductor, g.StartedAt = cmp.Or(g.Conductor, os.Getpid()), s.now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO check_groups (pgid, run_id, dir, conductor, started_at) VALUES (?, ?, ?, ?, ?)`,
		g.PGID, g.RunID, g.Dir, g.Conductor, g.StartedAt.Format(timeLayout))
	if err != nil {
		return CheckGroup{}, fmt.Errorf("record check process group %d: %w", g.PGID, err)
	}
	return g, nil
}

// RemoveCheckGroup forgets group pgid if conductor recorded it.
func (s *Store) RemoveCheckGroup(ctx context.Context, pgid, conductor int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM check_groups WHERE pgid = ? AND conductor = ?`, pgid, conductor); err != nil {
		return fmt.Errorf("forget check process group %d: %w", pgid, err)
	}
	return nil
}

// ListCheckGroups returns every check process group recorded, in the order
// they started.
func (s *Store) ListCheckGroups(ctx context.Context) ([]CheckGroup, error) {
	return queryAll(ctx, s.db, "list check process groups", scanCheckGroup,
		`SELECT pgid, run_id, dir, conductor, started_at FROM check_groups ORDER BY started_at, rowid`)
}

func scanCheckGroup(sc scanner) (CheckGroup, error) {
	var g CheckGroup
	var started string
	if err := sc.Scan(&g.PGID, &g.RunID, &g.Dir, &g.Conductor, &started); err != nil {
		return CheckGroup{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	g.StartedAt, err = parseTime(started)
	return g, err
}
