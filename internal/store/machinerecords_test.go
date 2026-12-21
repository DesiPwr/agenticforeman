package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

var figuresAt = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// twoReadings keeps two readings of a new machine, a minute apart, and
// returns them as kept.
func twoReadings(t *testing.T, s *Store) []MachineFigures {
	t.Helper()
	m := mustMachine(t, s, "ann-mbp")
	var kept []MachineFigures
	for _, f := range []MachineFigures{
		{MachineID: m.ID, At: figuresAt, SlotsBusy: 1, Load: 1.5, MemoryFreeMB: 4096, DiskFreeMB: 90000, Usage: 0.2, RoundTripMS: 12},
		{MachineID: m.ID, At: figuresAt.Add(time.Minute), SlotsBusy: 2, Load: 2.5, MemoryFreeMB: 2048, DiskFreeMB: 89000, Usage: 0.3, RoundTripMS: 15},
	} {
		got, err := s.AddMachineFigures(context.Background(), f)
		if err != nil {
			t.Fatal(err)
		}
		if got.ID == 0 {
			t.Fatalf("figures %+v have no id", got)
		}
		kept = append(kept, got)
	}
	return kept
}

// A machine's figures are kept over time and listed, oldest first, from a
// time on.
func TestMachineFiguresAreListedOverTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	kept := twoReadings(t, s)
	machine := kept[0].MachineID
	if all, err := s.ListMachineFigures(ctx, machine, time.Time{}); err != nil || !reflect.DeepEqual(all, kept) {
		t.Errorf("figures = %+v, %v; want %+v", all, err, kept)
	}
	if later, err := s.ListMachineFigures(ctx, machine, figuresAt.Add(30*time.Second)); err != nil || !reflect.DeepEqual(later, kept[1:]) {
		t.Errorf("figures since 09:00:30 = %+v, %v; want the second", later, err)
	}
	if now, err := s.AddMachineFigures(ctx, MachineFigures{MachineID: machine}); err != nil || now.At.IsZero() {
		t.Errorf("figures with no time = %+v, %v; want them stamped now", now, err)
	}
}

// One reading is read back and updated; a missing one is a miss.
func TestMachineFiguresAreReadAndUpdated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	f := twoReadings(t, s)[0]
	if got, err := s.GetMachineFigures(ctx, f.ID); err != nil || !reflect.DeepEqual(got, f) {
		t.Errorf("GetMachineFigures = %+v, %v; want %+v", got, err, f)
	}
	f.SlotsBusy, f.Load, f.MemoryFreeMB, f.DiskFreeMB, f.Usage, f.RoundTripMS = 3, 3.5, 1024, 88000, 0.4, 20
	if err := s.UpdateMachineFigures(ctx, f); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetMachineFigures(ctx, f.ID); err != nil || !reflect.DeepEqual(got, f) {
		t.Errorf("after update = %+v, %v; want %+v", got, err, f)
	}
	if _, err := s.GetMachineFigures(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing figures = %v; want ErrNotFound", err)
	}
	if err := s.UpdateMachineFigures(ctx, MachineFigures{ID: 999}); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating missing figures = %v; want ErrNotFound", err)
	}
}

// leaseRig is a store with a run and two machines, ann's and bob's.
type leaseRig struct {
	s        *Store
	run      int64
	ann, bob int64
}

func newLeaseRig(t *testing.T) leaseRig {
	t.Helper()
	s, _ := openTest(t)
	run, err := s.CreateRun(context.Background(), Run{Epic: "A", State: RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	return leaseRig{s: s, run: run.ID, ann: mustMachine(t, s, "ann-mbp").ID, bob: mustMachine(t, s, "bob-mini").ID}
}

func (r leaseRig) grant(machine int64, ticket string) (MachineLease, error) {
	return r.s.GrantMachineLease(context.Background(), MachineLease{RunID: r.run, MachineID: machine, Ticket: ticket})
}

func (r leaseRig) mustGrant(t *testing.T, machine int64, ticket string) MachineLease {
	t.Helper()
	l, err := r.grant(machine, ticket)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// A ticket lease names its run, ticket and machine, has its own id, and
// is granted once per live ticket.
func TestMachineLeasesAreGrantedOncePerTicket(t *testing.T) {
	t.Parallel()
	r := newLeaseRig(t)
	l := r.mustGrant(t, r.ann, "DEV-1")
	if l.ID == "" || l.RunID != r.run || l.GrantedAt.IsZero() || !l.RevokedAt.IsZero() {
		t.Fatalf("lease = %+v; want an id, its run, a grant time and no revocation", l)
	}
	if got, err := r.s.GetMachineLease(context.Background(), l.ID); err != nil || !reflect.DeepEqual(got, l) {
		t.Errorf("GetMachineLease = %+v, %v; want %+v", got, err, l)
	}
	if _, err := r.grant(r.bob, "DEV-1"); err == nil {
		t.Error("a ticket with a live lease was leased again")
	}
	if _, err := r.grant(r.bob, " "); err == nil {
		t.Error("a lease with no ticket was granted")
	}
	if live, err := r.s.LiveMachineLease(context.Background(), "DEV-1"); err != nil || live.ID != l.ID {
		t.Errorf("live lease of DEV-1 = %+v, %v; want %s", live, err, l.ID)
	}
	if _, err := r.s.LiveMachineLease(context.Background(), "DEV-9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("live lease of an unleased ticket = %v; want ErrNotFound", err)
	}
}

// A lease is revoked once, with a reason, and its ticket can then be
// leased again under a new id.
func TestMachineLeasesAreRevoked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newLeaseRig(t)
	l := r.mustGrant(t, r.ann, "DEV-1")
	if err := r.s.RevokeMachineLease(ctx, l.ID, "machine went offline"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.RevokeMachineLease(ctx, l.ID, "again"); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking twice = %v; want ErrNotFound", err)
	}
	if got, err := r.s.GetMachineLease(ctx, l.ID); err != nil || got.RevokedAt.IsZero() || got.RevokedWhy != "machine went offline" {
		t.Errorf("after revoke = %+v, %v; want revoked with its reason", got, err)
	}
	again := r.mustGrant(t, r.bob, "DEV-1")
	if again.ID == l.ID {
		t.Error("a new lease reused the old lease's id")
	}
}

// Each machine's leases list oldest first, revoked ones included.
func TestMachineLeasesAreListedByMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newLeaseRig(t)
	first := r.mustGrant(t, r.ann, "DEV-1")
	second := r.mustGrant(t, r.bob, "DEV-2")
	if err := r.s.RevokeMachineLease(ctx, first.ID, "drained"); err != nil {
		t.Fatal(err)
	}
	third := r.mustGrant(t, r.bob, "DEV-1")
	if got, err := r.s.ListMachineLeases(ctx, r.ann); err != nil || len(got) != 1 || got[0].ID != first.ID {
		t.Errorf("ann's leases = %+v, %v; want the revoked one", got, err)
	}
	if got, err := r.s.ListMachineLeases(ctx, r.bob); err != nil || !reflect.DeepEqual(got, []MachineLease{second, third}) {
		t.Errorf("bob's leases = %+v, %v; want DEV-2 then DEV-1", got, err)
	}
}
