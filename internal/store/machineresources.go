package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// MachineResources is a worker's whole resources report, as the
// JSON of a workerproto.Resources, kept beside the figures it holds for
// the figures MachineFigures lacks.
type MachineResources struct {
	ID        int64
	MachineID int64
	At        time.Time
	Body      string
}

// AddMachineResources keeps r.
func (s *Store) AddMachineResources(ctx context.Context, r MachineResources) error {
	what := fmt.Sprintf("record machine %d's resources", r.MachineID)
	if err := s.machineExists(ctx, r.MachineID); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	_, err := insertID(ctx, s.db, what, `INSERT INTO machine_resources (machine_id, at, body) VALUES (?, ?, ?)`,
		r.MachineID, r.At.UTC().Format(timeLayout), r.Body)
	return err
}

// ListMachineResources is a machine's reports at or after since, oldest
// first; a zero since lists them all.
func (s *Store) ListMachineResources(ctx context.Context, machine int64, since time.Time) ([]MachineResources, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list machine %d's resources", machine), scanMachineResources,
		`SELECT id, machine_id, at, body FROM machine_resources WHERE machine_id = ? AND at >= ? ORDER BY at, id`,
		machine, optionalStamp(since))
}

// LatestMachineResources is a machine's latest report, or an error
// wrapping ErrNotFound before its first.
func (s *Store) LatestMachineResources(ctx context.Context, machine int64) (MachineResources, error) {
	r, err := scanMachineResources(s.db.QueryRowContext(ctx,
		`SELECT id, machine_id, at, body FROM machine_resources WHERE machine_id = ? ORDER BY at DESC, id DESC LIMIT 1`, machine))
	if err != nil {
		return MachineResources{}, notFound(err, fmt.Sprintf("get machine %d's latest resources", machine))
	}
	return r, nil
}

func scanMachineResources(sc scanner) (MachineResources, error) {
	var r MachineResources
	var at string
	if err := sc.Scan(&r.ID, &r.MachineID, &at, &r.Body); err != nil {
		return MachineResources{}, err //nolint:wrapcheck // callers wrap
	}
	var err error
	r.At, err = parseTime(at)
	return r, err
}

// PruneMachineResources removes every machine's reports from before
// before, and says how many.
func (s *Store) PruneMachineResources(ctx context.Context, before time.Time) (int64, error) {
	return s.prune(ctx, "machine_resources", before)
}

// PruneMachineFigures removes every machine's figures from before before,
// and says how many.
func (s *Store) PruneMachineFigures(ctx context.Context, before time.Time) (int64, error) {
	return s.prune(ctx, "machine_figures", before)
}

// ThinMachineFigures keeps, of every machine's figures from before before,
// the first of each UTC hour, and says how many others it removed.
func (s *Store) ThinMachineFigures(ctx context.Context, before time.Time) (int64, error) {
	return s.thin(ctx, "machine_figures", before)
}

// ThinMachineResources is ThinMachineFigures for the whole reports.
func (s *Store) ThinMachineResources(ctx context.Context, before time.Time) (int64, error) {
	return s.thin(ctx, "machine_resources", before)
}

// thin removes table's rows from before before except each machine's
// first in each hour. Times are kept as UTC RFC 3339, so their first 13
// characters name the hour.
func (s *Store) thin(ctx context.Context, table string, before time.Time) (int64, error) {
	at := before.UTC().Format(timeLayout)
	q := `DELETE FROM ` + table + ` WHERE at < ? AND id NOT IN (SELECT MIN(id) FROM ` + table + ` WHERE at < ? GROUP BY machine_id, substr(at, 1, 13))` //nolint:gosec // G202: afm's own table names
	res, err := s.db.ExecContext(ctx, q, at, at)
	if err != nil {
		return 0, fmt.Errorf("thin %s: %w", table, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("thin %s: %w", table, err)
	}
	return n, nil
}

// prune removes table's rows from before before; table is one of afm's own.
func (s *Store) prune(ctx context.Context, table string, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE at < ?`, before.UTC().Format(timeLayout)) //nolint:gosec // G202: afm's own table names
	if err != nil {
		return 0, fmt.Errorf("prune %s: %w", table, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune %s: %w", table, err)
	}
	return n, nil
}

// MachineAlert is one of a machine's figures under its limit, such as low
// disk: raised once, open until the figure recovers.
type MachineAlert struct {
	ID        int64
	MachineID int64
	Figure    string
	Text      string
	RaisedAt  time.Time
	ClearedAt time.Time
}

// RaiseMachineAlert raises a for its machine and figure, and says whether
// it did: one already open for them is left as it is.
func (s *Store) RaiseMachineAlert(ctx context.Context, a MachineAlert) (bool, error) {
	what := fmt.Sprintf("raise machine %d's %s alert", a.MachineID, a.Figure)
	if strings.TrimSpace(a.Figure) == "" {
		return false, fmt.Errorf("%s: a figure is required", what)
	}
	if err := s.machineExists(ctx, a.MachineID); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO machine_alerts (machine_id, figure, text, raised_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (machine_id, figure) WHERE cleared_at = '' DO NOTHING`, a.MachineID, a.Figure, a.Text, s.stamp())
	return affected(res, err, what)
}

// ClearMachineAlert clears the machine's open alert for figure, and says
// whether there was one.
func (s *Store) ClearMachineAlert(ctx context.Context, machine int64, figure string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE machine_alerts SET cleared_at = ? WHERE machine_id = ? AND figure = ? AND cleared_at = ''`,
		s.stamp(), machine, figure)
	return affected(res, err, fmt.Sprintf("clear machine %d's %s alert", machine, figure))
}

// OpenMachineAlerts is every open alert, oldest first.
func (s *Store) OpenMachineAlerts(ctx context.Context) ([]MachineAlert, error) {
	return queryAll(ctx, s.db, "list open machine alerts", func(sc scanner) (MachineAlert, error) {
		var a MachineAlert
		var raised string
		if err := sc.Scan(&a.ID, &a.MachineID, &a.Figure, &a.Text, &raised); err != nil {
			return MachineAlert{}, err //nolint:wrapcheck // callers wrap
		}
		var err error
		a.RaisedAt, err = parseTime(raised)
		return a, err
	}, `SELECT id, machine_id, figure, text, raised_at FROM machine_alerts WHERE cleared_at = '' ORDER BY id`)
}

// MachineSuggestion is afm suggesting a machine's approved slots change,
// from and to, and why; a person accepts or dismisses it.
type MachineSuggestion struct {
	ID        int64
	MachineID int64
	From      int
	To        int
	Why       string
	RaisedAt  time.Time
}

// RaiseMachineSuggestion raises s for its machine and says whether it did:
// while one is unanswered, none is raised. It returns the open one.
func (s *Store) RaiseMachineSuggestion(ctx context.Context, sug MachineSuggestion) (MachineSuggestion, bool, error) {
	what := fmt.Sprintf("suggest machine %d's slots", sug.MachineID)
	if err := s.machineExists(ctx, sug.MachineID); err != nil {
		return MachineSuggestion{}, false, fmt.Errorf("%s: %w", what, err)
	}
	sug.RaisedAt = s.now().UTC()
	res, err := s.db.ExecContext(ctx, `INSERT INTO machine_suggestions (machine_id, slots_from, slots_to, why, raised_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (machine_id) WHERE answered_at = '' DO NOTHING`, sug.MachineID, sug.From, sug.To, sug.Why, sug.RaisedAt.Format(timeLayout))
	raised, err := affected(res, err, what)
	if err != nil {
		return MachineSuggestion{}, false, err
	}
	open, err := s.OpenMachineSuggestions(ctx)
	if err != nil {
		return MachineSuggestion{}, false, err
	}
	for _, o := range open {
		if o.MachineID == sug.MachineID {
			return o, raised, nil
		}
	}
	return MachineSuggestion{}, false, fmt.Errorf("%s: the suggestion is gone: %w", what, ErrNotFound)
}

// OpenMachineSuggestions is every unanswered suggestion, oldest first.
func (s *Store) OpenMachineSuggestions(ctx context.Context) ([]MachineSuggestion, error) {
	return queryAll(ctx, s.db, "list open machine suggestions", func(sc scanner) (MachineSuggestion, error) {
		var m MachineSuggestion
		var raised string
		if err := sc.Scan(&m.ID, &m.MachineID, &m.From, &m.To, &m.Why, &raised); err != nil {
			return MachineSuggestion{}, err //nolint:wrapcheck // callers wrap
		}
		var err error
		m.RaisedAt, err = parseTime(raised)
		return m, err
	}, `SELECT id, machine_id, slots_from, slots_to, why, raised_at FROM machine_suggestions WHERE answered_at = '' ORDER BY id`)
}

// AnswerMachineSuggestion answers an open suggestion; one answered or not
// there is a miss.
func (s *Store) AnswerMachineSuggestion(ctx context.Context, id int64, answer string) error {
	return execOne(ctx, s.db, fmt.Sprintf("answer machine suggestion %d", id),
		`UPDATE machine_suggestions SET answered_at = ?, answer = ? WHERE id = ? AND answered_at = ''`, s.stamp(), answer, id)
}

// LastMachineSuggestionAnswer is when the machine's latest answered
// suggestion was answered, accepted or dismissed; an error wrapping
// ErrNotFound when none was.
func (s *Store) LastMachineSuggestionAnswer(ctx context.Context, machineID int64) (time.Time, error) {
	what := fmt.Sprintf("read machine %d's last suggestion answer", machineID)
	var at string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(answered_at), '') FROM machine_suggestions WHERE machine_id = ? AND answered_at != ''`,
		machineID).Scan(&at)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", what, err)
	}
	if at == "" {
		return time.Time{}, fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	t, err := parseTime(at)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", what, err)
	}
	return t, nil
}

// affected is whether an insert or update touched a row.
func affected(res interface{ RowsAffected() (int64, error) }, err error, what string) (bool, error) {
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n > 0, nil
}
