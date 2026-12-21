package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A machine's state changes only from the states named, so a check-in and
// the offline sweep cannot undo each other's change.
func TestSwapMachineStateChangesOnlyFromTheStatesNamed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	cases := []struct {
		from []string
		to   string
		want bool
		then string
	}{
		{[]string{MachineOnline}, MachineOffline, false, MachineAsked},
		{[]string{MachineAsked, MachineApproved}, MachineOnline, true, MachineOnline},
		{[]string{MachineOnline}, MachineOffline, true, MachineOffline},
		{[]string{MachineOnline}, MachineOffline, false, MachineOffline},
	}
	for i, c := range cases {
		got, err := s.SwapMachineState(ctx, m.ID, c.from, c.to)
		if err != nil || got != c.want {
			t.Fatalf("case %d: SwapMachineState = %v, %v; want %v", i, got, err, c.want)
		}
		if now, _ := s.GetMachine(ctx, m.ID); now.State != c.then {
			t.Fatalf("case %d: state %s; want %s", i, now.State, c.then)
		}
	}
	if _, err := s.SwapMachineState(ctx, m.ID, []string{MachineOffline}, "gone"); err == nil {
		t.Error("an unknown state was set")
	}
	if _, err := s.SwapMachineState(ctx, 999, []string{MachineOffline}, MachineOnline); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown machine: %v; want ErrNotFound", err)
	}
}

// Seeing a machine keeps when, and nothing else of its record.
func TestSeeMachineKeepsOnlyWhen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	if err := s.SeeMachine(ctx, m.ID, at); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetMachine(ctx, m.ID)
	if !got.LastSeen.Equal(at) || got.State != m.State || got.Route != m.Route {
		t.Errorf("after SeeMachine = %+v; want last seen %s and the rest unchanged", got, at)
	}
	if err := s.SeeMachine(ctx, 999, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown machine: %v; want ErrNotFound", err)
	}
}

// Keeping a machine's link writes its addresses, route, versions and when
// it was seen, and leaves its state as another writer set it.
func TestSetMachineLinkLeavesTheState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	if _, err := s.SwapMachineState(ctx, m.ID, []string{MachineAsked}, MachineOffline); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	if err := s.SetMachineLink(ctx, m.ID, []string{"10.0.0.9"}, "10.0.0.1:7443", "v2", "p2", at); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetMachine(ctx, m.ID)
	if got.State != MachineOffline || got.Route != "10.0.0.1:7443" || got.AFMVersion != "v2" || got.PackVersion != "p2" ||
		len(got.Addresses) != 1 || !got.LastSeen.Equal(at) {
		t.Errorf("after SetMachineLink = %+v; want the link kept and still offline", got)
	}
	if err := s.SetMachineLink(ctx, 999, nil, "", "", "", at); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown machine: %v; want ErrNotFound", err)
	}
}

// LiveMachineLeases are the leases a machine holds now, not those taken
// back or another machine's.
func TestLiveMachineLeasesAreTheOnesHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newLeaseRig(t)
	a1, _ := r.grant(r.ann, "DEV-1")
	a2, _ := r.grant(r.ann, "DEV-2")
	if _, err := r.grant(r.bob, "DEV-3"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.RevokeMachineLease(ctx, a1.ID, "offline"); err != nil {
		t.Fatal(err)
	}
	got, err := r.s.LiveMachineLeases(ctx, r.ann)
	if err != nil || len(got) != 1 || got[0].ID != a2.ID {
		t.Errorf("LiveMachineLeases = %+v, %v; want only %s", got, err, a2.ID)
	}
}
