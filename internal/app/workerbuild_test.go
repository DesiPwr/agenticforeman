package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// After the API's own check, a machine passes the per-machine check when
// the conductor holds it and it is neither asked, declined nor removed.
func TestMachineAuthRefusesMachinesNotServed(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	b := newBackend(st, backendConfig{})
	for name, state := range map[string]string{"ann": store.MachineOnline, "bob": store.MachineAsked, "cat": store.MachineDeclined,
		"dan": store.MachineRemoved, "eve": store.MachineOffline, "fay": store.MachineApproved} {
		if _, err := st.CreateMachine(ctx, store.Machine{Name: name, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/workers/x/work", nil)
	for name, want := range map[string]error{"ann": nil, "eve": nil, "fay": nil, "bob": api.ErrForbidden, "cat": api.ErrForbidden,
		"dan": api.ErrForbidden, "zed": api.ErrNotFound} {
		err := b.machineAuth(r, name)
		if want == nil && err != nil || want != nil && !errors.Is(err, want) {
			t.Errorf("machineAuth(%s) = %v; want %v", name, err, want)
		}
	}
}

// The backend serves the worker routes through its desk: a machine with
// no work waiting gets none, and a lease it does not hold is refused.
func TestBackendBuildsOnWorkers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var wb api.WorkerBuildBackend = newBackend(st, backendConfig{})
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "ann", State: store.MachineOnline}); err != nil {
		t.Fatal(err)
	}
	g, err := wb.WorkerWork(ctx, "ann", &workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if g != nil || err != nil {
		t.Errorf("WorkerWork = %+v, %v; want no work", g, err)
	}
	if err := wb.WorkerPush(ctx, "ann", &workerproto.PushRequest{Lease: "L1", Ticket: "DEV-7", Branch: "b"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("WorkerPush under no lease: %v; want a conflict", err)
	}
	if _, err := wb.WorkerLeaseEvents(ctx, "ann", "L1", 0); !errors.Is(err, api.ErrConflict) {
		t.Errorf("WorkerLeaseEvents under no lease: %v; want a conflict", err)
	}
}
