package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The states of a worker machine. A machine asks to join and a
// person approves or declines it; an approved one is online while it
// keeps in touch and offline when it stops; its owner may pause it or
// drain it (finish what it holds, take nothing new); removed is the end.
const (
	MachineAsked    = "asked"
	MachineApproved = "approved"
	MachineDeclined = "declined"
	MachineOnline   = "online"
	MachineOffline  = "offline"
	MachinePaused   = "paused"
	MachineDraining = "draining"
	MachineRemoved  = "removed"
)

// MachineStates are every state a machine may be in.
var MachineStates = []string{MachineAsked, MachineApproved, MachineDeclined, MachineOnline, MachineOffline, MachinePaused, MachineDraining, MachineRemoved}

// Machine is one worker machine the conductor knows: who owns it
// (their GitHub login), the hash and fingerprint of the key it joined
// with, its state, the servers it serves, what its owner offers (slots,
// repos, hours) and what the operator allows, the afm and pack versions it
// runs, the addresses it can be reached at and the route in use, and when
// it was last heard from. Hours are as the owner wrote them, such as
// "Mon-Fri 09:00-18:00"; the part that schedules by them reads them.
type Machine struct {
	ID           int64
	Name         string
	Owner        string
	KeyHash      string
	Fingerprint  string
	State        string
	Servers      []string
	SlotsOffered int
	SlotsAllowed int
	ReposOffered []string
	ReposAllowed []string
	HoursOffered string
	HoursAllowed string
	AFMVersion   string
	PackVersion  string
	Addresses    []string
	Route        string
	LastSeen     time.Time
	CreatedAt    time.Time
}

func checkMachineState(state string) error {
	if !slices.Contains(MachineStates, state) {
		return fmt.Errorf("unknown machine state %q", state)
	}
	return nil
}

// CreateMachine keeps a new machine, asked unless m says otherwise, and
// returns it with its id. Names are unique.
func (s *Store) CreateMachine(ctx context.Context, m Machine) (Machine, error) {
	what := fmt.Sprintf("keep machine %q", m.Name)
	if strings.TrimSpace(m.Name) == "" {
		return Machine{}, fmt.Errorf("%s: a name is required", what)
	}
	if m.State == "" {
		m.State = MachineAsked
	}
	if err := checkMachineState(m.State); err != nil {
		return Machine{}, fmt.Errorf("%s: %w", what, err)
	}
	lists, err := jsonColumns(m.Servers, m.ReposOffered, m.ReposAllowed, m.Addresses)
	if err != nil {
		return Machine{}, fmt.Errorf("%s: %w", what, err)
	}
	m.CreatedAt = s.now().UTC()
	m.ID, err = insertID(ctx, s.db, what,
		`INSERT INTO machines (name, owner, key_hash, fingerprint, state, servers, slots_offered, slots_allowed,
			repos_offered, repos_allowed, hours_offered, hours_allowed, afm_version, pack_version, addresses, route, last_seen, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Name, m.Owner, m.KeyHash, m.Fingerprint, m.State, lists[0], m.SlotsOffered, m.SlotsAllowed,
		lists[1], lists[2], m.HoursOffered, m.HoursAllowed, m.AFMVersion, m.PackVersion, lists[3], m.Route,
		optionalStamp(m.LastSeen), m.CreatedAt.Format(timeLayout))
	if err != nil {
		return Machine{}, err
	}
	return m, nil
}

// UpdateMachine writes every field of m but its id and creation time.
func (s *Store) UpdateMachine(ctx context.Context, m Machine) error {
	what := fmt.Sprintf("update machine %d", m.ID)
	if err := checkMachineState(m.State); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	lists, err := jsonColumns(m.Servers, m.ReposOffered, m.ReposAllowed, m.Addresses)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return execOne(ctx, s.db, what,
		`UPDATE machines SET name = ?, owner = ?, key_hash = ?, fingerprint = ?, state = ?, servers = ?, slots_offered = ?,
			slots_allowed = ?, repos_offered = ?, repos_allowed = ?, hours_offered = ?, hours_allowed = ?, afm_version = ?,
			pack_version = ?, addresses = ?, route = ?, last_seen = ?
		 WHERE id = ?`,
		m.Name, m.Owner, m.KeyHash, m.Fingerprint, m.State, lists[0], m.SlotsOffered,
		m.SlotsAllowed, lists[1], lists[2], m.HoursOffered, m.HoursAllowed, m.AFMVersion,
		m.PackVersion, lists[3], m.Route, optionalStamp(m.LastSeen), m.ID)
}

const machineColumns = `id, name, owner, key_hash, fingerprint, state, servers, slots_offered, slots_allowed,
	repos_offered, repos_allowed, hours_offered, hours_allowed, afm_version, pack_version, addresses, route, last_seen, created_at`

// GetMachine is the machine with id, or an error wrapping ErrNotFound.
func (s *Store) GetMachine(ctx context.Context, id int64) (Machine, error) {
	m, err := scanMachine(s.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE id = ?`, id))
	if err != nil {
		return Machine{}, notFound(err, fmt.Sprintf("get machine %d", id))
	}
	return m, nil
}

// MachineByName is the machine named name, or an error wrapping
// ErrNotFound.
func (s *Store) MachineByName(ctx context.Context, name string) (Machine, error) {
	m, err := scanMachine(s.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE name = ?`, name))
	if err != nil {
		return Machine{}, notFound(err, fmt.Sprintf("get machine %q", name))
	}
	return m, nil
}

// ListMachines is every machine, by name, removed ones included.
func (s *Store) ListMachines(ctx context.Context) ([]Machine, error) {
	return queryAll(ctx, s.db, "list machines", scanMachine, `SELECT `+machineColumns+` FROM machines ORDER BY name`)
}

func scanMachine(sc scanner) (Machine, error) {
	var m Machine
	var servers, offered, allowed, addresses, seen, created string
	if err := sc.Scan(&m.ID, &m.Name, &m.Owner, &m.KeyHash, &m.Fingerprint, &m.State, &servers, &m.SlotsOffered, &m.SlotsAllowed,
		&offered, &allowed, &m.HoursOffered, &m.HoursAllowed, &m.AFMVersion, &m.PackVersion, &addresses, &m.Route, &seen, &created); err != nil {
		return Machine{}, err //nolint:wrapcheck // callers wrap, and must still see sql.ErrNoRows
	}
	for _, l := range []struct {
		raw  string
		into *[]string
	}{{servers, &m.Servers}, {offered, &m.ReposOffered}, {allowed, &m.ReposAllowed}, {addresses, &m.Addresses}} {
		if err := json.Unmarshal([]byte(l.raw), l.into); err != nil {
			return Machine{}, fmt.Errorf("read machine %d's lists: %w", m.ID, err)
		}
	}
	var err error
	if m.LastSeen, err = parseOptionalTime(seen); err != nil {
		return Machine{}, err
	}
	m.CreatedAt, err = parseTime(created)
	return m, err
}

// optionalStamp is t as stored, empty when it has not happened.
func optionalStamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}
