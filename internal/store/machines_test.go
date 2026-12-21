package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func newMachine(name string) Machine {
	return Machine{
		Name: name, Owner: "ann", KeyHash: "sha256:abc", Fingerprint: "SHA256:fp",
		Servers: []string{"personal"}, SlotsOffered: 3, ReposOffered: []string{"acme/web", "acme/api"},
		HoursOffered: "Mon-Fri 09:00-18:00", AFMVersion: "v0.9.0", PackVersion: "p1",
		Addresses: []string{"10.0.0.2:7070", "ann.local:7070"},
	}
}

// mustMachine creates newMachine(name) in s.
func mustMachine(t *testing.T, s *Store, name string) Machine {
	t.Helper()
	m, err := s.CreateMachine(context.Background(), newMachine(name))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A machine is created asked, with an id and a creation time; a name is
// required and unique.
func TestMachinesAreCreated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	if m.ID == 0 || m.State != MachineAsked || m.CreatedAt.IsZero() {
		t.Fatalf("created = %+v; want an id, state asked and a creation time", m)
	}
	if _, err := s.CreateMachine(ctx, newMachine("ann-mbp")); err == nil {
		t.Error("a second machine with the same name was created")
	}
	if _, err := s.CreateMachine(ctx, Machine{Name: " "}); err == nil {
		t.Error("a machine with no name was created")
	}
}

// A machine reads back by id and by name with every field it was created
// with, and lists by name.
func TestMachinesAreReadAndListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	bob := mustMachine(t, s, "bob-mini")
	ann := mustMachine(t, s, "ann-mbp")
	if got, err := s.GetMachine(ctx, ann.ID); err != nil || !reflect.DeepEqual(got, ann) {
		t.Errorf("GetMachine = %+v, %v; want %+v", got, err, ann)
	}
	if got, err := s.MachineByName(ctx, "ann-mbp"); err != nil || !reflect.DeepEqual(got, ann) {
		t.Errorf("MachineByName = %+v, %v; want %+v", got, err, ann)
	}
	if list, err := s.ListMachines(ctx); err != nil || !reflect.DeepEqual(list, []Machine{ann, bob}) {
		t.Errorf("list = %+v, %v; want ann-mbp then bob-mini", list, err)
	}
}

// Every field a later part needs survives an update.
func TestMachinesAreUpdated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	m.State, m.SlotsAllowed, m.ReposAllowed, m.HoursAllowed = MachineApproved, 2, []string{"acme/web"}, "Mon-Fri 10:00-17:00"
	m.Route, m.LastSeen, m.AFMVersion = "10.0.0.2:7070", time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), "v0.9.1"
	m.Owner, m.KeyHash, m.Fingerprint, m.Servers = "ann2", "sha256:def", "SHA256:fp2", []string{"personal", "team"}
	m.SlotsOffered, m.ReposOffered, m.HoursOffered = 4, []string{"acme/web"}, "every day"
	m.PackVersion, m.Addresses = "p2", []string{"10.0.0.3:7070"}
	if err := s.UpdateMachine(ctx, m); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetMachine(ctx, m.ID); err != nil || !reflect.DeepEqual(got, m) {
		t.Errorf("after update = %+v, %v; want %+v", got, err, m)
	}
}

// Every machine state is a known one, and an unknown one is refused.
func TestMachineStatesAreChecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m, err := s.CreateMachine(ctx, newMachine("ann-mbp"))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range MachineStates {
		m.State = st
		if err := s.UpdateMachine(ctx, m); err != nil {
			t.Errorf("state %s: %v", st, err)
		}
	}
	if len(MachineStates) != 8 {
		t.Errorf("states = %v; want asked, approved, declined, online, offline, paused, draining, removed", MachineStates)
	}
	m.State = "lost"
	if err := s.UpdateMachine(ctx, m); err == nil {
		t.Error("an unknown state was kept")
	}
	if _, err := s.CreateMachine(ctx, Machine{Name: "x", State: "lost"}); err == nil {
		t.Error("a machine was created in an unknown state")
	}
}

// A lookup or update of a machine that is not there is a miss.
func TestMachineMissesAreNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	for name, err := range map[string]error{
		"get":     func() error { _, err := s.GetMachine(ctx, 99); return err }(),
		"by name": func() error { _, err := s.MachineByName(ctx, "nobody"); return err }(),
		"update":  s.UpdateMachine(ctx, Machine{ID: 99, Name: "x", State: MachineOnline}),
		"history": func() error {
			_, err := s.AddMachineHistory(ctx, MachineHistory{MachineID: 99, By: "ann", What: "x"})
			return err
		}(),
		"figures": func() error { _, err := s.AddMachineFigures(ctx, MachineFigures{MachineID: 99}); return err }(),
		"lease": func() error {
			_, err := s.GrantMachineLease(ctx, MachineLease{MachineID: 99, Ticket: "DEV-1"})
			return err
		}(),
		"get lease":  func() error { _, err := s.GetMachineLease(ctx, "nope"); return err }(),
		"revoke":     s.RevokeMachineLease(ctx, "nope", "gone"),
		"get record": func() error { _, err := s.GetMachineHistory(ctx, 99); return err }(),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: err = %v; want ErrNotFound", name, err)
		}
	}
}

// A machine's history says who did what and when, oldest first, and one
// entry can be read back and its detail updated.
func TestMachineHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m, err := s.CreateMachine(ctx, newMachine("ann-mbp"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.AddMachineHistory(ctx, MachineHistory{MachineID: m.ID, By: "ann", What: "asked", Detail: "3 slots"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMachineHistory(ctx, MachineHistory{MachineID: m.ID, By: "naresh", What: "approved"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMachineHistory(ctx, MachineHistory{MachineID: m.ID, What: "x"}); err == nil {
		t.Error("history with no one who did it was kept")
	}
	got, err := s.ListMachineHistory(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].What != "asked" || got[0].By != "ann" || got[0].Detail != "3 slots" || got[1].What != "approved" || got[0].At.IsZero() {
		t.Fatalf("history = %+v; want asked by ann then approved", got)
	}
	first.Detail = "3 slots, then 2"
	if err := s.UpdateMachineHistory(ctx, first); err != nil {
		t.Fatal(err)
	}
	if one, err := s.GetMachineHistory(ctx, first.ID); err != nil || one.Detail != "3 slots, then 2" {
		t.Errorf("entry after update = %+v, %v", one, err)
	}
	if err := s.UpdateMachineHistory(ctx, MachineHistory{ID: 999}); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating a missing entry = %v; want ErrNotFound", err)
	}
}
