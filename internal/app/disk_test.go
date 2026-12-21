package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A check that waits for disk space is recorded as the capacity checks
// record a ticket that waits, so the inbox lists it the same way.
func TestDiskGuardRecordsAWaitingCheckAsACapacityWait(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "n", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	g := runDisk(cli.RunOptions{Repo: t.TempDir()}, pack.Pack{Disk: pack.Disk{HostMinGB: 30}}, st, r.ID, nil, nil)
	if g.Limits.HostMin != 30*disk.GB || g.Limits.DockerMin != disk.DefaultDockerMin || g.Limits.Floor != disk.DefaultFloor {
		t.Errorf("limits = %+v, want the pack's host threshold and afm's defaults", g.Limits)
	}
	g.Note(ctx, "DEV-7", "low disk: 9.0 GB free on the host, under 30 GB")
	b := &backend{st: st}
	waiting, err := b.waitingForDisk(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if waiting["DEV-7"] != "low disk: 9.0 GB free on the host, under 30 GB" {
		t.Errorf("waiting = %v, want DEV-7 with why", waiting)
	}
	g.Note(ctx, "DEV-7", "")
	evs, err := st.ListSubjectEvents(ctx, r.ID, "DEV-7", scheduler.CapacityEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	if state, _ := scheduler.CapacityState(evs); state != scheduler.CapacityCleared {
		t.Errorf("capacity state after the check started = %q, want cleared", state)
	}
}

func TestUseDiskGivesTheGuardToTheCapacityChecks(t *testing.T) {
	t.Parallel()
	g := &disk.Guard{Read: func(context.Context) (disk.Space, error) { return disk.Space{HostFree: disk.GB}, nil }}
	gate := &capacity.Gate{}
	useDisk(scheduler.Deps{Capacity: gate}, g)
	if gate.Disk == nil || gate.Disk.Low(context.Background()) == "" {
		t.Errorf("the capacity gate does not check the disk: %+v", gate.Disk)
	}
}
