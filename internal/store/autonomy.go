package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Switch is one of the operator's switches for what afm does without
// asking: its name, whether it is on, and who set it when. A
// switch never set is not kept; its default applies.
type Switch struct {
	Name string
	On   bool
	By   string
	At   time.Time
}

// SetSwitch keeps sw, replacing what was kept for its name.
func (s *Store) SetSwitch(ctx context.Context, sw Switch) error {
	what := fmt.Sprintf("set switch %s", sw.Name)
	if strings.TrimSpace(sw.Name) == "" {
		return fmt.Errorf("%s: a name is required", what)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO switches (name, on_, set_by, set_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (name) DO UPDATE SET on_ = excluded.on_, set_by = excluded.set_by, set_at = excluded.set_at`,
		sw.Name, sw.On, sw.By, s.stamp())
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// Switches are every switch kept, by name.
func (s *Store) Switches(ctx context.Context) ([]Switch, error) {
	return queryAll(ctx, s.db, "list the switches", scanSwitch,
		`SELECT name, on_, set_by, set_at FROM switches ORDER BY name`)
}

func scanSwitch(sc scanner) (Switch, error) {
	var sw Switch
	var at string
	if err := sc.Scan(&sw.Name, &sw.On, &sw.By, &at); err != nil {
		return Switch{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	sw.At, err = parseTime(at)
	return sw, err
}
