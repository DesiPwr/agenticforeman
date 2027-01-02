package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// dockerWith is a Docker of 32 GiB, 20 used, 12 of it by the check
// container named name.
func dockerWith(name string) resources.DockerMemory {
	return resources.DockerMemory{TotalBytes: 32 * gib, UsedBytes: 20 * gib, Containers: []resources.ContainerMemory{
		{Name: name, Bytes: 12 * gib}, {Name: "acme-db-1", Bytes: 8 * gib},
	}}
}

// A run's check is found among Docker's containers by its ticket's stack,
// in the run's own repo and in another of its repos, so the next check is
// not held for memory it already uses.
func TestRunChecksHoldOnlyWhatTheyMayStillTake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, repo := range []string{"acme/pipes", "acme/web"} {
		st, r := checkQueueStore(t)
		for _, k := range []string{"DEV-1", "DEV-2"} {
			if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: k, State: "building", Repo: repo}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.RecordCheckUsage(ctx, repo, "make test", store.CheckUsage{CoresAvg: 0.1, MemoryPeak: 15 * gib}); err != nil {
			t.Fatal(err)
		}
		room := capacity.MachineRoom{Cores: 8, DockerFree: 24 * gib}
		q := newCheckQueue(st, "mac", filepath.Join(t.TempDir(), "checks.json"), "test",
			func(context.Context) (capacity.MachineRoom, error) { return room, nil }, nil)
		a := checkAdmitter{q: q, machine: "mac", run: r.ID, runRepo: r.Repo, repo: repoOfTicket(st, r)}
		if _, err := a.AdmitCheck(ctx, "DEV-1", "make test"); err != nil {
			t.Fatal(err)
		}
		// The sandbox of a repo's tickets names its stacks by laneRunName.
		project := sandbox.ProjectName(laneRunName(r.ID, r.Repo, repo), "DEV-1")
		d := dockerWith(project + "-afm-check-1795000000000000000")
		room = capacity.MachineRoom{Cores: 8, DockerFree: 19 * gib, Checks: checksIn(d)}
		within, cancel := context.WithTimeout(ctx, 20*time.Second)
		if _, err := a.AdmitCheck(within, "DEV-2", "make test"); err != nil {
			t.Errorf("%s: %v; want it admitted: 19 GiB free less 3 still to grow leaves its 15 and the margin", repo, err)
		}
		cancel()
	}
}

// A worker reports what its leased checks use, so the conductor holds only
// what each may still grow by; a report without it, an older worker's,
// holds their whole peaks.
func TestWorkerChecksHoldOnlyWhatTheyMayStillTake(t *testing.T) {
	t.Parallel()
	if a := secondWorkerCheck(t, func(*workerproto.Resources) {}); !a.Admitted {
		t.Errorf("the second check waits: %s; want it admitted beside the first, part grown", a.Why)
	}
	a := secondWorkerCheck(t, func(r *workerproto.Resources) { r.Checks = nil })
	if a.Admitted || !strings.Contains(a.Why, "may still take 10.0 GiB") {
		t.Errorf("an older worker: admitted = %v, why = %q; want the first check's whole peak held", a.Admitted, a.Why)
	}
}

// secondWorkerCheck admits a check of a 10 GiB peak on a worker, has the
// worker report it using 12 GiB with 12 free, as change leaves the report,
// and asks for another like it.
func secondWorkerCheck(t *testing.T, change func(*workerproto.Resources)) *workerproto.CheckAdmitAnswer {
	t.Helper()
	ctx := context.Background()
	f := newBackendFixture(t)
	leases := workerWithLeases(t, f, "ann", 32, 16<<10, "DEV-1", "DEV-2")
	if err := f.st.RecordCheckUsage(ctx, "acme/pipes", "make test", store.CheckUsage{CoresAvg: 1, MemoryPeak: 10 * gib}); err != nil {
		t.Fatal(err)
	}
	admit := func(key string) *workerproto.CheckAdmitAnswer {
		ans, err := f.b.WorkerCheckAdmit(ctx, "ann", &workerproto.CheckAdmit{Machine: "ann", Lease: leases[key], ID: key, Repo: "acme/pipes", Check: "make test"})
		if err != nil {
			t.Fatal(err)
		}
		return ans
	}
	if a := admit("DEV-1"); !a.Admitted {
		t.Fatalf("the first check waits: %s", a.Why)
	}
	w := reading(&workerMachine{m: capacity.Machine{FreeMemory: 8 * gib, CPUIdle: 50}}, &fakeProcs{})
	w.cpus = 32
	w.docker = func(context.Context) (resources.DockerMemory, error) {
		return dockerWith(sandbox.ProjectName("w"+worker.LeaseTag(leases["DEV-1"]), "DEV-1") + "-afm-check-1795000000000000000"), nil
	}
	rep, err := w.read(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	change(rep)
	keepWorkerReport(t, f, rep)
	return admit("DEV-2")
}

// keepWorkerReport keeps rep as its machine's latest.
func keepWorkerReport(t *testing.T, f *backendFixture, rep *workerproto.Resources) {
	t.Helper()
	ctx := context.Background()
	m, err := f.st.MachineByName(ctx, rep.Machine)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.AddMachineResources(ctx, store.MachineResources{MachineID: m.ID, At: time.Now().Add(time.Second), Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// A worker's report names no check but those under a lease, and those by
// the lease alone.
func TestAWorkerReportsOnlyItsLeasedChecks(t *testing.T) {
	t.Parallel()
	d := resources.DockerMemory{Containers: []resources.ContainerMemory{
		{Name: "wk3v9q2xa-dev-1-afm-check-1", Bytes: 2 * gib},
		{Name: "afm7-dev-2-afm-check-2", Bytes: gib}, // a conductor's own
		{Name: "wk3v9q2xa-dev-1-postgres-1", Bytes: gib},
	}}
	got := leasedChecks(d)
	if len(got) != 1 || got[0] != (workerproto.CheckMemory{Lease: "k3v9q2xa", MemoryMB: 2048}) {
		t.Errorf("checks = %+v; want the lease's one at 2048 MB", got)
	}
}
