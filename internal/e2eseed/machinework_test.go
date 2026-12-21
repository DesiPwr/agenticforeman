package e2eseed

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A joined machine is put online building a ticket, with a day's figures
// and the step times of a finished build, and its running work can then be
// finished, for the remote resources flows.
func TestSeedMachineWorkAndFinishIt(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := SeedMachine(ctx, path, "box=SHA256:abc"); err != nil {
		t.Fatal(err)
	}
	if err := SeedMachineWork(ctx, path, "acme/widgets", "box"); err != nil {
		t.Fatalf("SeedMachineWork: %v", err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m, err := st.MachineByName(ctx, "box")
	if err != nil || m.State != store.MachineOnline || m.LastSeen.IsZero() {
		t.Fatalf("machine = %+v, %v; want it online, seen", m, err)
	}
	l, err := st.LiveMachineLease(ctx, WorkerTicket)
	if err != nil || l.MachineID != m.ID {
		t.Errorf("lease of %s = %+v, %v; want box's", WorkerTicket, l, err)
	}
	figs, err := st.ListMachineFigures(ctx, m.ID, time.Now().Add(-24*time.Hour))
	if err != nil || len(figs) < 2 {
		t.Errorf("figures = %d, %v; want a day's", len(figs), err)
	}
	steps, err := st.ListTicketSteps(ctx, store.StepFilter{Machine: "box", Ticket: WorkerBuilt})
	if err != nil || len(steps) != len(store.TicketStepNames) || steps[len(steps)-1].Outcome != store.StepDone {
		t.Errorf("steps of %s = %+v, %v; want a finished build", WorkerBuilt, steps, err)
	}
	if err := FinishMachineWork(ctx, path, "box"); err != nil {
		t.Fatalf("FinishMachineWork: %v", err)
	}
	if _, err := st.LiveMachineLease(ctx, WorkerTicket); err == nil {
		t.Error("the running ticket still holds its lease")
	}
	if err := SeedMachineWork(ctx, path, "acme/widgets", "nobody"); err == nil {
		t.Error("seeded work for no machine")
	}
}
