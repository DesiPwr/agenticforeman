package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// AllServers in Machine.Servers means the machine serves every server of
// the conductor. An empty list serves none.
const AllServers = "*"

// Serves reports whether the machine serves the server named server: its
// servers name it, or every server. A machine serving none takes no work.
func (m Machine) Serves(server string) bool {
	return slices.Contains(m.Servers, AllServers) || slices.Contains(m.Servers, server)
}

// JoinLink is one of the conductor's join links: its one-time
// code, who made it and when, when it expires, and when and by whom it was
// used or turned off. At most one link is live: making a new one turns the
// last off.
type JoinLink struct {
	ID        int64
	Code      string
	MadeBy    string
	MadeAt    time.Time
	ExpiresAt time.Time
	UsedAt    time.Time
	UsedBy    string
	OffAt     time.Time
	OffBy     string
}

const joinLinkColumns = `id, code, made_by, made_at, expires_at, used_at, used_by, off_at, off_by`

// MakeJoinLink turns any live link off and keeps a new one with code,
// lasting ttl.
func (s *Store) MakeJoinLink(ctx context.Context, code, by string, ttl time.Duration) (JoinLink, error) {
	what := "make a join link"
	if strings.TrimSpace(code) == "" || strings.TrimSpace(by) == "" || ttl <= 0 {
		return JoinLink{}, fmt.Errorf("%s: a code, who and a lifetime are required", what)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return JoinLink{}, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	now := s.now().UTC()
	l := JoinLink{Code: code, MadeBy: by, MadeAt: now, ExpiresAt: now.Add(ttl)}
	if _, err := tx.ExecContext(ctx, `UPDATE join_links SET off_at = ?, off_by = ? WHERE off_at = ''`, now.Format(timeLayout), by); err != nil {
		return JoinLink{}, fmt.Errorf("%s: turn the last off: %w", what, err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO join_links (code, made_by, made_at, expires_at) VALUES (?, ?, ?, ?)`,
		code, by, now.Format(timeLayout), l.ExpiresAt.Format(timeLayout))
	if err != nil {
		return JoinLink{}, fmt.Errorf("%s: %w", what, err)
	}
	if l.ID, err = res.LastInsertId(); err != nil {
		return JoinLink{}, fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return JoinLink{}, fmt.Errorf("%s: %w", what, err)
	}
	return l, nil
}

// LatestJoinLink is the last link made, live or not, or an error wrapping
// ErrNotFound when none was.
func (s *Store) LatestJoinLink(ctx context.Context) (JoinLink, error) {
	l, err := scanJoinLink(s.db.QueryRowContext(ctx, `SELECT `+joinLinkColumns+` FROM join_links ORDER BY id DESC LIMIT 1`))
	if err != nil {
		return JoinLink{}, notFound(err, "get the latest join link")
	}
	return l, nil
}

// JoinLinkByCode is the link with code, or an error wrapping ErrNotFound.
func (s *Store) JoinLinkByCode(ctx context.Context, code string) (JoinLink, error) {
	l, err := scanJoinLink(s.db.QueryRowContext(ctx, `SELECT `+joinLinkColumns+` FROM join_links WHERE code = ?`, code))
	if err != nil {
		return JoinLink{}, notFound(err, "get a join link")
	}
	return l, nil
}

// TurnOffJoinLink turns the live link off; with none live it answers
// ErrNotFound.
func (s *Store) TurnOffJoinLink(ctx context.Context, by string) error {
	return execOne(ctx, s.db, "turn the join link off",
		`UPDATE join_links SET off_at = ?, off_by = ? WHERE off_at = '' AND used_at = ''`, s.stamp(), by)
}

// UseJoinLink marks link id used by the machine named by, once: a link
// used or turned off already answers ErrNotFound, so two machines racing
// on one link cannot both join by it. Expiry is the caller's to check.
func (s *Store) UseJoinLink(ctx context.Context, id int64, by string) error {
	return execOne(ctx, s.db, fmt.Sprintf("use join link %d", id),
		`UPDATE join_links SET used_at = ?, used_by = ? WHERE id = ? AND used_at = '' AND off_at = ''`, s.stamp(), by, id)
}

func scanJoinLink(sc scanner) (JoinLink, error) {
	var l JoinLink
	var made, expires, used, off string
	if err := sc.Scan(&l.ID, &l.Code, &l.MadeBy, &made, &expires, &used, &l.UsedBy, &off, &l.OffBy); err != nil {
		return JoinLink{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var errs [4]error
	l.MadeAt, errs[0] = parseTime(made)
	l.ExpiresAt, errs[1] = parseTime(expires)
	l.UsedAt, errs[2] = parseOptionalTime(used)
	l.OffAt, errs[3] = parseOptionalTime(off)
	return l, errors.Join(errs[:]...)
}

// DefaultLinkHours is how long a join link lasts unless the operator set
// otherwise.
const DefaultLinkHours = 24

// DefaultFiguresHours is how many hours a worker's figures are kept at
// full detail unless the operator set otherwise.
const DefaultFiguresHours = 24

// MaxFiguresHours is the longest full-detail window: the week figures are
// kept at all.
const MaxFiguresHours = 168

// WorkerSettings are the conductor's worker settings: how many hours a
// new join link lasts, and how many a worker's figures are kept at full
// detail before they are thinned.
type WorkerSettings struct {
	LinkHours    int
	FiguresHours int
}

// WorkerSettings are the kept settings, or the defaults.
func (s *Store) WorkerSettings(ctx context.Context) (WorkerSettings, error) {
	var w WorkerSettings
	err := s.db.QueryRowContext(ctx, `SELECT link_hours, figures_hours FROM worker_settings WHERE id = 1`).Scan(&w.LinkHours, &w.FiguresHours)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerSettings{LinkHours: DefaultLinkHours, FiguresHours: DefaultFiguresHours}, nil
	}
	if err != nil {
		return WorkerSettings{}, fmt.Errorf("read the join settings: %w", err)
	}
	return w, nil
}

// SetWorkerSettings keeps w; a link must last at least an hour.
func (s *Store) SetWorkerSettings(ctx context.Context, w WorkerSettings) error {
	if w.LinkHours < 1 {
		return fmt.Errorf("keep the join settings: a link must last at least an hour, not %d", w.LinkHours)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO worker_settings (id, link_hours) VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET link_hours = excluded.link_hours`, w.LinkHours); err != nil {
		return fmt.Errorf("keep the join settings: %w", err)
	}
	return nil
}

// SetFiguresHours keeps how many hours a worker's figures stay at full
// detail: at least one, at most MaxFiguresHours.
func (s *Store) SetFiguresHours(ctx context.Context, hours int) error {
	if hours < 1 || hours > MaxFiguresHours {
		return fmt.Errorf("keep the figures window: it is 1 to %d hours, not %d", MaxFiguresHours, hours)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO worker_settings (id, link_hours, figures_hours) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET figures_hours = excluded.figures_hours`, DefaultLinkHours, hours); err != nil {
		return fmt.Errorf("keep the figures window: %w", err)
	}
	return nil
}

// MachineJoin is a machine's join request as the conductor keeps it: the
// id the machine reads its answer by, the public half of its machine key,
// the request and the checks' figures as sent (JSON), afm's
// recommendation (JSON), and, once approved, the machine's API key sealed
// to its machine key, which the conductor cannot open.
type MachineJoin struct {
	MachineID      int64
	RequestID      string
	PublicKey      string
	Request        string
	Facts          string
	Recommendation string
	SealedKey      string
	AskedAt        time.Time
}

const machineJoinColumns = `machine_id, request_id, public_key, request, facts, recommendation, sealed_key, asked_at`

// AddMachineJoin keeps j, stamped now.
func (s *Store) AddMachineJoin(ctx context.Context, j MachineJoin) (MachineJoin, error) {
	what := fmt.Sprintf("keep machine %d's join request", j.MachineID)
	if err := s.machineExists(ctx, j.MachineID); err != nil {
		return MachineJoin{}, fmt.Errorf("%s: %w", what, err)
	}
	j.AskedAt = s.now().UTC()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO machine_joins (`+machineJoinColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		j.MachineID, j.RequestID, j.PublicKey, j.Request, j.Facts, j.Recommendation, j.SealedKey, j.AskedAt.Format(timeLayout)); err != nil {
		return MachineJoin{}, fmt.Errorf("%s: %w", what, err)
	}
	return j, nil
}

// SetMachineJoinKey keeps the sealed API key approval issued a machine.
func (s *Store) SetMachineJoinKey(ctx context.Context, machine int64, sealed string) error {
	return execOne(ctx, s.db, fmt.Sprintf("keep machine %d's sealed key", machine),
		`UPDATE machine_joins SET sealed_key = ? WHERE machine_id = ?`, sealed, machine)
}

// MachineJoinByRequest is the join request with id, or ErrNotFound.
func (s *Store) MachineJoinByRequest(ctx context.Context, id string) (MachineJoin, error) {
	j, err := scanMachineJoin(s.db.QueryRowContext(ctx, `SELECT `+machineJoinColumns+` FROM machine_joins WHERE request_id = ?`, id))
	if err != nil {
		return MachineJoin{}, notFound(err, "get a join request")
	}
	return j, nil
}

// MachineJoinOf is a machine's join request, or ErrNotFound.
func (s *Store) MachineJoinOf(ctx context.Context, machine int64) (MachineJoin, error) {
	j, err := scanMachineJoin(s.db.QueryRowContext(ctx, `SELECT `+machineJoinColumns+` FROM machine_joins WHERE machine_id = ?`, machine))
	if err != nil {
		return MachineJoin{}, notFound(err, fmt.Sprintf("get machine %d's join request", machine))
	}
	return j, nil
}

func scanMachineJoin(sc scanner) (MachineJoin, error) {
	var j MachineJoin
	var asked string
	if err := sc.Scan(&j.MachineID, &j.RequestID, &j.PublicKey, &j.Request, &j.Facts, &j.Recommendation, &j.SealedKey, &asked); err != nil {
		return MachineJoin{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	j.AskedAt, err = parseTime(asked)
	return j, err
}

// WorkerRefusal is one join or machine call the conductor refused: who
// tried (a machine's name, or the address a link was tried from), what,
// why, and when.
type WorkerRefusal struct {
	ID     int64
	At     time.Time
	Who    string
	What   string
	Detail string
}

// AddWorkerRefusal keeps r, stamped now.
func (s *Store) AddWorkerRefusal(ctx context.Context, r WorkerRefusal) (WorkerRefusal, error) {
	what := "record a refused worker call"
	if strings.TrimSpace(r.Who) == "" || strings.TrimSpace(r.What) == "" {
		return WorkerRefusal{}, fmt.Errorf("%s: who and what are required", what)
	}
	r.At = s.now().UTC()
	var err error
	r.ID, err = insertID(ctx, s.db, what, `INSERT INTO worker_refusals (at, who, what, detail) VALUES (?, ?, ?, ?)`,
		r.At.Format(timeLayout), r.Who, r.What, r.Detail)
	if err != nil {
		return WorkerRefusal{}, err
	}
	return r, nil
}

// ListWorkerRefusals are every refused call, oldest first.
func (s *Store) ListWorkerRefusals(ctx context.Context) ([]WorkerRefusal, error) {
	return queryAll(ctx, s.db, "list refused worker calls", func(sc scanner) (WorkerRefusal, error) {
		var r WorkerRefusal
		var at string
		if err := sc.Scan(&r.ID, &at, &r.Who, &r.What, &r.Detail); err != nil {
			return WorkerRefusal{}, err //nolint:wrapcheck // queryAll wraps
		}
		var err error
		r.At, err = parseTime(at)
		return r, err
	}, `SELECT id, at, who, what, detail FROM worker_refusals ORDER BY id`)
}
