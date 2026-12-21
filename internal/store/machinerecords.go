package store

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"
)

// MachineHistory is one thing done to or by a machine: who did it, what,
// any detail, and when.
type MachineHistory struct {
	ID        int64
	MachineID int64
	By        string
	What      string
	Detail    string
	At        time.Time
}

// machineExists answers ErrNotFound for a machine the store does not
// hold, so a record of one is a miss rather than a foreign key error.
func (s *Store) machineExists(ctx context.Context, id int64) error {
	_, err := s.GetMachine(ctx, id)
	return err
}

// AddMachineHistory keeps h, stamped now, and returns it with its id.
func (s *Store) AddMachineHistory(ctx context.Context, h MachineHistory) (MachineHistory, error) {
	what := fmt.Sprintf("record %q on machine %d", h.What, h.MachineID)
	if strings.TrimSpace(h.By) == "" || strings.TrimSpace(h.What) == "" {
		return MachineHistory{}, fmt.Errorf("%s: who and what are required", what)
	}
	if err := s.machineExists(ctx, h.MachineID); err != nil {
		return MachineHistory{}, fmt.Errorf("%s: %w", what, err)
	}
	h.At = s.now().UTC()
	var err error
	h.ID, err = insertID(ctx, s.db, what,
		`INSERT INTO machine_history (machine_id, by_, what, detail, at) VALUES (?, ?, ?, ?, ?)`,
		h.MachineID, h.By, h.What, h.Detail, h.At.Format(timeLayout))
	if err != nil {
		return MachineHistory{}, err
	}
	return h, nil
}

// UpdateMachineHistory rewrites an entry's who, what and detail.
func (s *Store) UpdateMachineHistory(ctx context.Context, h MachineHistory) error {
	return execOne(ctx, s.db, fmt.Sprintf("update machine history %d", h.ID),
		`UPDATE machine_history SET by_ = ?, what = ?, detail = ? WHERE id = ?`, h.By, h.What, h.Detail, h.ID)
}

const machineHistoryColumns = `id, machine_id, by_, what, detail, at`

// GetMachineHistory is one history entry, or an error wrapping
// ErrNotFound.
func (s *Store) GetMachineHistory(ctx context.Context, id int64) (MachineHistory, error) {
	h, err := scanMachineHistory(s.db.QueryRowContext(ctx, `SELECT `+machineHistoryColumns+` FROM machine_history WHERE id = ?`, id))
	if err != nil {
		return MachineHistory{}, notFound(err, fmt.Sprintf("get machine history %d", id))
	}
	return h, nil
}

// ListMachineHistory is a machine's history, oldest first.
func (s *Store) ListMachineHistory(ctx context.Context, machine int64) ([]MachineHistory, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list machine %d's history", machine), scanMachineHistory,
		`SELECT `+machineHistoryColumns+` FROM machine_history WHERE machine_id = ? ORDER BY id`, machine)
}

func scanMachineHistory(sc scanner) (MachineHistory, error) {
	var h MachineHistory
	var at string
	if err := sc.Scan(&h.ID, &h.MachineID, &h.By, &h.What, &h.Detail, &at); err != nil {
		return MachineHistory{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	h.At, err = parseTime(at)
	return h, err
}

// MachineFigures are one reading of a machine: slots in use, its load
// average, free memory and disk, its owner's plan usage (0 to 1) and the
// round trip to the conductor.
type MachineFigures struct {
	ID           int64
	MachineID    int64
	At           time.Time
	SlotsBusy    int
	Load         float64
	MemoryFreeMB int
	DiskFreeMB   int
	Usage        float64
	RoundTripMS  int
}

// AddMachineFigures keeps f, at now when f has no time, and returns it
// with its id.
func (s *Store) AddMachineFigures(ctx context.Context, f MachineFigures) (MachineFigures, error) {
	what := fmt.Sprintf("record machine %d's figures", f.MachineID)
	if err := s.machineExists(ctx, f.MachineID); err != nil {
		return MachineFigures{}, fmt.Errorf("%s: %w", what, err)
	}
	if f.At.IsZero() {
		f.At = s.now()
	}
	f.At = f.At.UTC()
	var err error
	f.ID, err = insertID(ctx, s.db, what,
		`INSERT INTO machine_figures (machine_id, at, slots_busy, load, memory_free_mb, disk_free_mb, usage, round_trip_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.MachineID, f.At.Format(timeLayout), f.SlotsBusy, f.Load, f.MemoryFreeMB, f.DiskFreeMB, f.Usage, f.RoundTripMS)
	if err != nil {
		return MachineFigures{}, err
	}
	return f, nil
}

// UpdateMachineFigures rewrites one reading's figures.
func (s *Store) UpdateMachineFigures(ctx context.Context, f MachineFigures) error {
	return execOne(ctx, s.db, fmt.Sprintf("update machine figures %d", f.ID),
		`UPDATE machine_figures SET slots_busy = ?, load = ?, memory_free_mb = ?, disk_free_mb = ?, usage = ?, round_trip_ms = ? WHERE id = ?`,
		f.SlotsBusy, f.Load, f.MemoryFreeMB, f.DiskFreeMB, f.Usage, f.RoundTripMS, f.ID)
}

const machineFiguresColumns = `id, machine_id, at, slots_busy, load, memory_free_mb, disk_free_mb, usage, round_trip_ms`

// GetMachineFigures is one reading, or an error wrapping ErrNotFound.
func (s *Store) GetMachineFigures(ctx context.Context, id int64) (MachineFigures, error) {
	f, err := scanMachineFigures(s.db.QueryRowContext(ctx, `SELECT `+machineFiguresColumns+` FROM machine_figures WHERE id = ?`, id))
	if err != nil {
		return MachineFigures{}, notFound(err, fmt.Sprintf("get machine figures %d", id))
	}
	return f, nil
}

// ListMachineFigures is a machine's readings at or after since, oldest
// first; a zero since lists them all.
func (s *Store) ListMachineFigures(ctx context.Context, machine int64, since time.Time) ([]MachineFigures, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list machine %d's figures", machine), scanMachineFigures,
		`SELECT `+machineFiguresColumns+` FROM machine_figures WHERE machine_id = ? AND at >= ? ORDER BY at, id`,
		machine, optionalStamp(since))
}

func scanMachineFigures(sc scanner) (MachineFigures, error) {
	var f MachineFigures
	var at string
	if err := sc.Scan(&f.ID, &f.MachineID, &at, &f.SlotsBusy, &f.Load, &f.MemoryFreeMB, &f.DiskFreeMB, &f.Usage, &f.RoundTripMS); err != nil {
		return MachineFigures{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	f.At, err = parseTime(at)
	return f, err
}

// MachineLease is a ticket leased to a machine to build: its own id, which
// every message about the work carries so a machine whose lease was taken
// back is told apart, the run the ticket is built in, when it was granted,
// and when and why it was revoked. A ticket holds at most one live lease.
type MachineLease struct {
	ID         string
	RunID      int64
	Ticket     string
	MachineID  int64
	GrantedAt  time.Time
	RevokedAt  time.Time
	RevokedWhy string
}

// GrantMachineLease leases l's ticket to l's machine under a new id. A
// ticket with a live lease is refused.
func (s *Store) GrantMachineLease(ctx context.Context, l MachineLease) (MachineLease, error) {
	what := fmt.Sprintf("lease %s to machine %d", l.Ticket, l.MachineID)
	if strings.TrimSpace(l.Ticket) == "" {
		return MachineLease{}, fmt.Errorf("%s: a ticket is required", what)
	}
	if err := s.machineExists(ctx, l.MachineID); err != nil {
		return MachineLease{}, fmt.Errorf("%s: %w", what, err)
	}
	l.ID, l.GrantedAt, l.RevokedAt, l.RevokedWhy = rand.Text(), s.now().UTC(), time.Time{}, ""
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO machine_leases (id, run_id, ticket_key, machine_id, granted_at) VALUES (?, ?, ?, ?, ?)`,
		l.ID, l.RunID, l.Ticket, l.MachineID, l.GrantedAt.Format(timeLayout)); err != nil {
		return MachineLease{}, fmt.Errorf("%s: %w", what, err)
	}
	return l, nil
}

// RevokeMachineLease takes a live lease back, saying why. A lease not
// live, or not there, is a miss.
func (s *Store) RevokeMachineLease(ctx context.Context, id, why string) error {
	return execOne(ctx, s.db, "revoke machine lease "+id,
		`UPDATE machine_leases SET revoked_at = ?, revoked_why = ? WHERE id = ? AND revoked_at = ''`, s.stamp(), why, id)
}

const machineLeaseColumns = `id, run_id, ticket_key, machine_id, granted_at, revoked_at, revoked_why`

// GetMachineLease is the lease with id, live or not, or an error wrapping
// ErrNotFound.
func (s *Store) GetMachineLease(ctx context.Context, id string) (MachineLease, error) {
	l, err := scanMachineLease(s.db.QueryRowContext(ctx, `SELECT `+machineLeaseColumns+` FROM machine_leases WHERE id = ?`, id))
	if err != nil {
		return MachineLease{}, notFound(err, "get machine lease "+id)
	}
	return l, nil
}

// LiveMachineLease is the ticket's live lease, or an error wrapping
// ErrNotFound when no machine holds it.
func (s *Store) LiveMachineLease(ctx context.Context, ticket string) (MachineLease, error) {
	l, err := scanMachineLease(s.db.QueryRowContext(ctx,
		`SELECT `+machineLeaseColumns+` FROM machine_leases WHERE ticket_key = ? AND revoked_at = ''`, ticket))
	if err != nil {
		return MachineLease{}, notFound(err, "get the live machine lease of "+ticket)
	}
	return l, nil
}

// ListMachineLeases is every lease a machine was granted, oldest first.
func (s *Store) ListMachineLeases(ctx context.Context, machine int64) ([]MachineLease, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list machine %d's leases", machine), scanMachineLease,
		`SELECT `+machineLeaseColumns+` FROM machine_leases WHERE machine_id = ? ORDER BY granted_at, rowid`, machine)
}

func scanMachineLease(sc scanner) (MachineLease, error) {
	var l MachineLease
	var granted, revoked string
	if err := sc.Scan(&l.ID, &l.RunID, &l.Ticket, &l.MachineID, &granted, &revoked, &l.RevokedWhy); err != nil {
		return MachineLease{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	var err error
	if l.GrantedAt, err = parseTime(granted); err != nil {
		return MachineLease{}, err
	}
	l.RevokedAt, err = parseOptionalTime(revoked)
	return l, err
}
