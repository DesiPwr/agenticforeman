package scheduler

import (
	"context"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// busyMachine has no room until freed, as a capacity check and as the
// checks of a pinned machine.
type busyMachine struct {
	mu    sync.Mutex
	freed bool
}

func (m *busyMachine) free() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freed = true
}

func (m *busyMachine) busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.freed
}

func (m *busyMachine) Check(context.Context, int, int) capacity.Verdict {
	if m.busy() {
		return capacity.Verdict{Check: capacity.CheckCPU, Reason: "CPU idle 3% is under the floor of 25%"}
	}
	return capacity.Verdict{}
}

func (m *busyMachine) Place(context.Context, tracker.Ticket) (Place, error) {
	return Place{Machine: Conductor}, nil
}

func (m *busyMachine) MayTake(context.Context, tracker.Ticket, Room, string) (string, error) {
	if m.busy() {
		return "its plan usage 90% is at or over 80%", nil
	}
	return "", nil
}

// outlast is one run of a ticket waiting for a machine, one held for a
// person, or both.
type outlast struct {
	name       string
	waits      bool // DEV-1 waits for the machine
	held       bool // DEV-2 is held for a person
	pinned     bool // DEV-1 waits for the machine it is pinned to
	inProgress bool // DEV-1 is in progress in the tracker while it waits
}

// A ticket waiting only for a machine keeps the run going, though a
// listing does not have it ready, as it is in progress in the tracker; a
// ticket held for a person does not.
func TestARunOutlastsAWaitForAMachine(t *testing.T) {
	t.Parallel()
	for _, tt := range []outlast{
		{name: "capacity", waits: true},
		{name: "capacity, in progress in the tracker", waits: true, inProgress: true},
		{name: "pinned machine, in progress in the tracker", waits: true, pinned: true, inProgress: true},
		{name: "held for a person", held: true},
		{name: "capacity and held for a person", waits: true, held: true, inProgress: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, s, m := tt.rig(t)
			done := runAsync(context.Background(), s)
			if tt.waits {
				tt.waitOut(t, r, m, done)
			}
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			tt.check(t, r)
		})
	}
}

func (tt outlast) rig(t *testing.T) (*rig, *Scheduler, *busyMachine) {
	t.Helper()
	r := newRig(t)
	var keys []string
	if tt.waits {
		r.tracker.add(readyTicket("DEV-1"))
		keys = append(keys, "DEV-1")
	}
	if tt.held {
		r.tracker.held = []tracker.Held{{Ticket: readyTicket("DEV-2"), Reason: "needs a person"}}
		keys = append(keys, "DEV-2")
	}
	m := &busyMachine{}
	if tt.pinned {
		r.placement = m
		pin(t, r, "DEV-1", Conductor)
	}
	s := r.scheduler(t, 1)
	if !tt.pinned {
		s.d.Capacity = m
	}
	planned(s, keys...)
	return r, s, m
}

// waitOut checks the run goes on while DEV-1 waits, then frees the machine.
func (tt outlast) waitOut(t *testing.T, r *rig, m *busyMachine, done chan error) {
	t.Helper()
	waitFor(t, "DEV-1 to wait", func() bool { return r.ticketState("DEV-1") == StateQueued })
	if tt.inProgress {
		if err := r.tracker.MoveTo(context.Background(), "DEV-1", "In Progress"); err != nil {
			t.Fatal(err)
		}
	}
	stillRunning(t, r, done, 3)
	m.free()
}

func (tt outlast) check(t *testing.T, r *rig) {
	t.Helper()
	if tt.waits {
		if got := r.ticket(t, "DEV-1").State; got != StateDone {
			t.Errorf("DEV-1 = %q, want built once the machine had room", got)
		}
	}
	if tt.held {
		if got := r.ticket(t, "DEV-2").State; got != StateHeld {
			t.Errorf("DEV-2 = %q, want still held for a person", got)
		}
	}
}
