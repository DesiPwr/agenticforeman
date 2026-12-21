package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// LogLine is one line the server logged about a run. Attrs is its
// attributes as a JSON object.
type LogLine struct {
	ID        int64
	RunID     int64
	Level     string
	Message   string
	Attrs     string
	CreatedAt time.Time
}

// AppendLog keeps a log line, stamping its time unless it has one. The run
// must exist.
func (s *Store) AppendLog(ctx context.Context, l LogLine) (LogLine, error) {
	if l.CreatedAt.IsZero() {
		l.CreatedAt = s.now().UTC()
	}
	if l.Attrs == "" {
		l.Attrs = "{}"
	}
	id, err := insertID(ctx, s.db, fmt.Sprintf("append log line in run %d", l.RunID),
		`INSERT INTO logs (run_id, level, message, attrs, created_at) VALUES (?, ?, ?, ?, ?)`,
		l.RunID, l.Level, l.Message, l.Attrs, l.CreatedAt.UTC().Format(timeLayout))
	if err != nil {
		return LogLine{}, err
	}
	l.ID = id
	return l, nil
}

// LogFilter narrows a run's log lines: Levels to those at one of the
// levels, Ticket to those whose ticket attribute names it. Empty keeps all.
type LogFilter struct {
	Levels []string
	Ticket string
}

// ListLogs returns up to limit of a run's log lines that pass f after the
// given ID, oldest first. Filtering in the query keeps a page full however
// few lines pass.
func (s *Store) ListLogs(ctx context.Context, runID int64, f LogFilter, afterID int64, limit int) ([]LogLine, error) {
	where := []string{"run_id = ?", "id > ?"}
	args := []any{runID, afterID}
	if len(f.Levels) > 0 {
		where = append(where, "level IN (?"+strings.Repeat(", ?", len(f.Levels)-1)+")")
		for _, l := range f.Levels {
			args = append(args, l)
		}
	}
	if f.Ticket != "" {
		where = append(where, "json_extract(attrs, '$.ticket') = ?")
		args = append(args, f.Ticket)
	}
	args = append(args, limit)
	return queryAll(ctx, s.db, fmt.Sprintf("list log lines of run %d", runID), scanLog,
		`SELECT id, run_id, level, message, attrs, created_at FROM logs WHERE `+strings.Join(where, " AND ")+` ORDER BY id LIMIT ?`,
		args...)
}

func scanLog(sc scanner) (LogLine, error) {
	var l LogLine
	var created string
	if err := sc.Scan(&l.ID, &l.RunID, &l.Level, &l.Message, &l.Attrs, &created); err != nil {
		return LogLine{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	l.CreatedAt, err = parseTime(created)
	return l, err
}
