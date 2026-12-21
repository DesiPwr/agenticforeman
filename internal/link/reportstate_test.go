package link

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A link report keeps the worker's addresses, route and versions and
// leaves its state alone: the watch over workers may mark it
// offline while the report is on its way, and the report, read before,
// must not put it back online.
func TestALinkReportLeavesTheMachinesStateAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := startConductor(t, store.MachineOnline)
	defer f.stop()
	stale := f.machine
	if ok, err := f.st.SwapMachineState(ctx, f.machine.ID, []string{store.MachineOnline}, store.MachineOffline); err != nil || !ok {
		t.Fatalf("mark offline: %v, %v", ok, err)
	}
	rep := Report{Machine: "ann-mbp", Addresses: []string{"10.0.0.2"}, Route: f.addr, Versions: f.versions}
	if _, err := f.srv.record(ctx, stale, rep); err != nil {
		t.Fatal(err)
	}
	got, err := f.st.GetMachine(ctx, f.machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.MachineOffline || got.Route != f.addr || got.AFMVersion != "v1.2.0" || len(got.Addresses) != 1 {
		t.Errorf("after the report = %+v; want still offline, with the route, versions and addresses kept", got)
	}
}
