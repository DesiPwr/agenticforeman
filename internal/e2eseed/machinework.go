package e2eseed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The tickets the remote resources flows see on a worker:
// WorkerTicket it builds now, WorkerBuilt it built earlier.
const (
	WorkerTicket = "DEV-91"
	WorkerBuilt  = "DEV-92"
)

// SeedMachineWork puts the joined machine name online, as a worker that
// checked in, building WorkerTicket in a run of repo under a live lease,
// with an hour of figures and the step times of WorkerBuilt, a build it
// finished, so Setup's rows and panel have something to show. Building on
// a worker is DEV-404's part; this stands in for it.
func SeedMachineWork(ctx context.Context, path, repo, name string) error {
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("seed %s's work: %w", name, err)
	}
	defer func() { _ = st.Close() }()
	m, err := st.MachineByName(ctx, name)
	if err != nil {
		return fmt.Errorf("seed %s's work: %w", name, err)
	}
	now := time.Now().UTC()
	m.State, m.LastSeen = store.MachineOnline, now
	if err := st.UpdateMachine(ctx, m); err != nil {
		return fmt.Errorf("seed %s's work: %w", name, err)
	}
	run, err := st.CreateRun(ctx, store.Run{Epic: "e2e worker", Repo: repo, StartedBy: "e2e", State: "running"})
	if err != nil {
		return fmt.Errorf("seed %s's work: %w", name, err)
	}
	if _, err := st.GrantMachineLease(ctx, store.MachineLease{RunID: run.ID, Ticket: WorkerTicket, MachineID: m.ID}); err != nil {
		return fmt.Errorf("seed %s's work: %w", name, err)
	}
	for i := range 6 {
		f := store.MachineFigures{MachineID: m.ID, At: now.Add(time.Duration(i-6) * 10 * time.Minute), SlotsBusy: i % 2,
			Load: 0.5 + float64(i)/4, MemoryFreeMB: 8000 - 300*i, DiskFreeMB: 90000, Usage: 0.1, RoundTripMS: 3 + i}
		if _, err := st.AddMachineFigures(ctx, f); err != nil {
			return fmt.Errorf("seed %s's figures: %w", name, err)
		}
	}
	return seedSteps(ctx, st, run.ID, name, now)
}

// seedSteps keeps WorkerBuilt's finished build on machine, two minutes a
// step, ending an hour before now, and WorkerTicket's build so far.
func seedSteps(ctx context.Context, st *store.Store, run int64, machine string, now time.Time) error {
	at := now.Add(-time.Hour - 12*time.Minute)
	for i, step := range store.TicketStepNames {
		outcome := store.StepNext
		if i == len(store.TicketStepNames)-1 {
			outcome = store.StepDone
		}
		if _, err := st.AddTicketStep(ctx, store.TicketStep{RunID: run, Ticket: WorkerBuilt, Machine: machine, Step: step,
			StartedAt: at, EndedAt: at.Add(2 * time.Minute), Outcome: outcome}); err != nil {
			return fmt.Errorf("seed %s's steps: %w", WorkerBuilt, err)
		}
		at = at.Add(2 * time.Minute)
	}
	start := now.Add(-3 * time.Minute)
	if _, err := st.AddTicketStep(ctx, store.TicketStep{RunID: run, Ticket: WorkerTicket, Machine: machine, Step: store.StepStart,
		StartedAt: start, EndedAt: start.Add(time.Minute), Outcome: store.StepNext}); err != nil {
		return fmt.Errorf("seed %s's steps: %w", WorkerTicket, err)
	}
	if _, err := st.AddTicketStep(ctx, store.TicketStep{RunID: run, Ticket: WorkerTicket, Machine: machine, Step: store.StepStack,
		StartedAt: start.Add(time.Minute)}); err != nil {
		return fmt.Errorf("seed %s's steps: %w", WorkerTicket, err)
	}
	return nil
}

// FinishMachineWork ends every live lease of the machine name, as its
// running work finishing does.
func FinishMachineWork(ctx context.Context, path, name string) error {
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("finish %s's work: %w", name, err)
	}
	defer func() { _ = st.Close() }()
	m, err := st.MachineByName(ctx, name)
	if err != nil {
		return fmt.Errorf("finish %s's work: %w", name, err)
	}
	leases, err := st.ListMachineLeases(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("finish %s's work: %w", name, err)
	}
	for _, l := range leases {
		if !l.RevokedAt.IsZero() {
			continue
		}
		if err := st.RevokeMachineLease(ctx, l.ID, "built"); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("finish %s's work: %w", name, err)
		}
	}
	return nil
}
