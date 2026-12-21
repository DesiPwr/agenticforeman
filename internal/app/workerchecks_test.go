package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The conductor's check runner leaves a ticket a worker machine holds,
// whose worktree is there, and takes it back once the lease ends.
func TestOnWorkerSkipsTicketsAWorkerHolds(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "t", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMachine(ctx, store.Machine{Name: "ann", State: store.MachineOnline})
	if err != nil {
		t.Fatal(err)
	}
	skip := onWorker(st)
	if skip(ctx, "DEV-7") {
		t.Error("a ticket no worker holds is skipped")
	}
	l, err := st.GrantMachineLease(ctx, store.MachineLease{RunID: run.ID, Ticket: "DEV-7", MachineID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !skip(ctx, "DEV-7") || skip(ctx, "DEV-8") {
		t.Error("want DEV-7, which ann holds, skipped and DEV-8 not")
	}
	if err := st.RevokeMachineLease(ctx, l.ID, "built"); err != nil {
		t.Fatal(err)
	}
	if skip(ctx, "DEV-7") {
		t.Error("a ticket whose lease ended is still skipped")
	}
}
