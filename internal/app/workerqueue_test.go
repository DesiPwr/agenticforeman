package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerWithLeases keeps an online worker reporting cores CPUs and Docker
// room of free MiB, holding a lease for each key.
func workerWithLeases(t *testing.T, f *backendFixture, name string, cores, freeMB int, keys ...string) map[string]string {
	t.Helper()
	ctx := context.Background()
	m, err := f.st.CreateMachine(ctx, store.Machine{Name: name, State: store.MachineOnline})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(workerproto.Resources{Machine: name, CPUs: cores, DockerLimitMB: 16 << 10, DockerUsedMB: 16<<10 - freeMB})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddMachineResources(ctx, store.MachineResources{MachineID: m.ID, At: time.Now(), Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	leases := map[string]string{}
	for _, k := range keys {
		l, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: f.run.ID, Ticket: k, MachineID: m.ID})
		if err != nil {
			t.Fatal(err)
		}
		leases[k] = l.ID
	}
	return leases
}

// A worker's in-stack checks wait in the conductor's queue for that
// worker, admitted by the cores and Docker memory it reports, and what one
// measured is kept beside the stack peaks for the next.
func TestWorkerChecksWaitForRoomOnTheirWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	repo := "acme/pipes"
	leases := workerWithLeases(t, f, "ann", 8, 8<<10, "DEV-1", "DEV-2", "DEV-3")
	if err := f.st.RecordCheckUsage(ctx, repo, "make test", store.CheckUsage{CoresAvg: 4, MemoryPeak: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	admit := func(key, id string) *workerproto.CheckAdmitAnswer {
		t.Helper()
		ans, err := f.b.WorkerCheckAdmit(ctx, "ann", &workerproto.CheckAdmit{Machine: "ann", Lease: leases[key], ID: id, Repo: repo, Check: "make test"})
		if err != nil {
			t.Fatal(err)
		}
		return ans
	}
	if a := admit("DEV-1", "a"); !a.Admitted {
		t.Fatalf("first = %+v; want it admitted", a)
	}
	a := admit("DEV-2", "b")
	if a.Admitted || !strings.Contains(a.Why, "waits for room on ann to run make test") || !strings.Contains(a.Why, "cores") {
		t.Fatalf("second = %+v; want it waiting for ann's cores, 4 + 4 over 8 less the margin", a)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-2", scheduler.CapacityEventKinds...)
	if state, why := scheduler.CapacityState(evs); err != nil || state != scheduler.CapacityWaiting || !strings.Contains(why, "waits for room on ann") {
		t.Errorf("DEV-2's capacity = %q %q, %v; want its wait shown on the ticket", state, why, err)
	}
	done := &workerproto.CheckDone{Machine: "ann", Lease: leases["DEV-1"], ID: "a", Cores: 5, CoresPeak: 6, MemoryPeak: 2 << 30}
	if err := f.b.WorkerCheckDone(ctx, "ann", done); err != nil {
		t.Fatal(err)
	}
	if a := admit("DEV-2", "b"); !a.Admitted {
		t.Errorf("second after the first ended = %+v; want it admitted", a)
	}
	got, err := f.st.CheckUsage(ctx, repo, "make test")
	if err != nil || got.CoresAvg != 5 || got.MemoryPeak != 2<<30 {
		t.Errorf("recorded = %+v, %v; want what the worker's check measured", got, err)
	}
	workerWithLeases(t, f, "bob", 8, 8<<10)
	_, err = f.b.WorkerCheckAdmit(ctx, "bob", &workerproto.CheckAdmit{Machine: "bob", Lease: leases["DEV-3"], ID: "c", Check: "make test"})
	if !errors.Is(err, api.ErrConflict) {
		t.Errorf("another machine's lease: err = %v; want it refused as a conflict", err)
	}
}

// A worker's one test is measured as every one test is, whichever test it
// runs.
func TestAWorkersOneTestIsMeasuredAsTheOneTest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	repo := "acme/pipes"
	leases := workerWithLeases(t, f, "ann", 8, 8<<10, "DEV-1")
	one := &workerproto.CheckAdmit{Machine: "ann", Lease: leases["DEV-1"], ID: "d", Repo: repo, Check: "test TestSave"}
	if a, err := f.b.WorkerCheckAdmit(ctx, "ann", one); err != nil || !a.Admitted {
		t.Fatalf("admit = %+v, %v; want the test admitted", a, err)
	}
	if err := f.b.WorkerCheckDone(ctx, "ann", &workerproto.CheckDone{Machine: "ann", Lease: leases["DEV-1"], ID: "d", Cores: 1}); err != nil {
		t.Fatal(err)
	}
	if u, err := f.st.CheckUsage(ctx, repo, oneTest); err != nil || u.CoresAvg != 1 {
		t.Errorf("one test's use = %+v, %v; want the worker's test recorded as the one test", u, err)
	}
}

// Placement reads a worker's room from its latest report: the cores its
// CPU idle leaves, its load when idle was not read, and Docker's free
// memory.
func TestPlacerRoomOfAWorkersReport(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r    workerproto.Resources
		want fleet.Room
	}{
		{workerproto.Resources{CPUs: 8, CPUIdle: 25, Load: 7, DockerLimitMB: 4096, DockerUsedMB: 1024}, fleet.Room{Cores: 2, DockerFree: 3 << 30}},
		{workerproto.Resources{CPUs: 8, CPUIdle: -1, Load: 5}, fleet.Room{Cores: 3, DockerFree: capacity.Unknown}},
		{workerproto.Resources{CPUs: 4, CPUIdle: -1, Load: 9}, fleet.Room{Cores: 0, DockerFree: capacity.Unknown}},
	} {
		if got := placerRoomOf(&c.r); got != c.want {
			t.Errorf("placerRoomOf(%+v) = %+v; want %+v", c.r, got, c.want)
		}
	}
}

// A worker's Docker memory, as it last reported it, holds a check that
// would not fit there.
func TestWorkerChecksWaitForDockerMemoryOnTheirWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	leases := workerWithLeases(t, f, "ann", 32, 2<<10, "DEV-1", "DEV-2")
	if err := f.st.RecordCheckUsage(ctx, "acme/pipes", "make test", store.CheckUsage{CoresAvg: 1, MemoryPeak: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	ask := func(key, id string) bool {
		ans, err := f.b.WorkerCheckAdmit(ctx, "ann", &workerproto.CheckAdmit{Machine: "ann", Lease: leases[key], ID: id, Repo: "acme/pipes", Check: "make test"})
		if err != nil {
			t.Fatal(err)
		}
		return ans.Admitted
	}
	if !ask("DEV-1", "a") || ask("DEV-2", "b") {
		t.Error("want the first admitted and the second held: 2 GiB free, less the first's 1 GiB and its own, leaves none of the 512 MiB margin")
	}
}
