package app

import (
	"context"
	"encoding/json"
	"errors"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

type workerMachine struct {
	mu  sync.Mutex
	m   capacity.Machine
	err error
}

func (f *workerMachine) Read(context.Context) (capacity.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m, f.err
}

type fakeProcs struct{ cpu float64 }

func (f *fakeProcs) Processes(context.Context) ([]resources.Process, error) {
	return []resources.Process{{PGID: 1, Usage: resources.Usage{CPUPercent: f.cpu, MemoryBytes: gib}}}, nil
}

func reading(m *workerMachine, procs *fakeProcs) workerReading {
	return workerReading{
		machine: m, procs: procs, goos: "darwin", cpus: 8,
		memoryTotal: func(context.Context) int64 { return 32 * gib },
		docker: func(context.Context) (resources.DockerMemory, error) {
			return resources.DockerMemory{TotalBytes: 16 * gib, UsedBytes: 2 * gib}, nil
		},
		disk:  func(context.Context) (disk.Space, error) { return disk.Space{HostFree: 100 * disk.GB}, nil },
		power: func(context.Context) (string, int) { return workerproto.PowerBattery, 70 },
		sample: func(context.Context) (resources.Sample, error) {
			return resources.Sample{Plan: &resources.PlanUsage{Current: 0.25, Weekly: 0.4}}, nil
		},
		peak: &stackPeak{},
	}
}

// A worker's report carries its plan usage and afm's running agents and
// stacks, each with its share, as its server samples them.
func TestAWorkerReportsItsPlanUsageAgentsAndStacks(t *testing.T) {
	t.Parallel()
	w := reading(&workerMachine{m: capacity.Machine{FreeMemory: 8 * gib, CPUIdle: 50}}, &fakeProcs{cpu: 300})
	w.sample = func(context.Context) (resources.Sample, error) {
		return resources.Sample{
			Plan: &resources.PlanUsage{Current: 0.3, Weekly: 0.55},
			Tickets: []resources.TicketUsage{
				{Ticket: "DEV-1", Usage: resources.Usage{CPUPercent: 120}, Stack: resources.Usage{CPUPercent: 20, MemoryBytes: 2 * gib}},
				{Ticket: "DEV-2", Usage: resources.Usage{CPUPercent: 80}},
			},
			Agents: []resources.AgentUsage{{Agent: "builder-DEV-1", Usage: resources.Usage{CPUPercent: 100, MemoryBytes: gib}}},
		}, nil
	}
	r, err := w.read(context.Background(), "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if r.Usage != 0.3 || r.WeeklyUsage != 0.55 {
		t.Errorf("usage %v, weekly %v; want the server's 0.3 and 0.55", r.Usage, r.WeeklyUsage)
	}
	if len(r.Agents) != 1 || r.Agents[0].Name != "builder-DEV-1" || len(r.Stacks) != 1 || r.Stacks[0].MemoryMB != 2048 || r.SlotsBusy != 2 {
		t.Errorf("agents %+v, stacks %+v, busy %d; want the builder, DEV-1's 2 GB stack and two tickets", r.Agents, r.Stacks, r.SlotsBusy)
	}
	if r.OwnerCPUPercent != 100 {
		t.Errorf("owner CPU %v; want 300 less afm's 200", r.OwnerCPUPercent)
	}
}

// A worker affords stacks by the same rules as the conductor, Docker's
// room divided by its largest measured stack: a large stack measured,
// here or by its server before, affords fewer.
func TestAWorkersLargestMeasuredStackLowersWhatItAffords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Memory and CPU to spare, so Docker's room is what binds.
	w := reading(&workerMachine{m: capacity.Machine{FreeMemory: 64 * gib, CPUIdle: 90}}, &fakeProcs{})
	w.cpus = 64
	small, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	w.sample = func(context.Context) (resources.Sample, error) {
		return resources.Sample{Tickets: []resources.TicketUsage{{Ticket: "DEV-1", Stack: resources.Usage{MemoryBytes: 4 * gib}}}}, nil
	}
	measured, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	// Docker: 16 GiB less 2 used less the 512 MiB margin, so 13.5 GiB.
	if small.Affordable != 23 || measured.Affordable != 1+3 {
		t.Errorf("affordable %d with no stack measured, %d with a 4 GB stack; want 23 (600 MB a stack) and 4 (1 busy, 3 of 4 GB)",
			small.Affordable, measured.Affordable)
	}
	w.sample = func(context.Context) (resources.Sample, error) { return resources.Sample{}, nil }
	if after, err := w.read(ctx, "ann-mbp"); err != nil || after.Affordable != 3 {
		t.Errorf("affordable %d, %v once the stack stopped; want 3, its peak still counted", after.Affordable, err)
	}
	stored := reading(&workerMachine{m: capacity.Machine{FreeMemory: 64 * gib, CPUIdle: 90}}, &fakeProcs{})
	stored.cpus = 64
	stored.stackPeak = func(context.Context) int64 { return 6 * gib }
	if r, err := stored.read(ctx, "ann-mbp"); err != nil || r.Affordable != 2 {
		t.Errorf("affordable %d, %v with the server's measured 6 GB peak; want 2", r.Affordable, err)
	}
}

// A worker reports its figures, and how many agents and stacks it
// can afford by afm's own rules: more free memory affords more, and the
// owner's own load rising affords fewer until it is quiet again.
func TestAWorkerWorksOutWhatItAffords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &workerMachine{m: capacity.Machine{FreeMemory: 4 * gib, Load: 1, CPUIdle: 80}}
	procs := &fakeProcs{cpu: 50}
	w := reading(m, procs)
	low, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if low.Machine != "ann-mbp" || low.OS != "darwin" || low.MemoryFreeMB != 4096 || low.MemoryTotalMB != 32768 || low.CPUs != 8 || low.DockerLimitMB != 16384 ||
		low.DiskFreeMB != int(100*disk.GB>>20) || low.Power != workerproto.PowerBattery || low.BatteryPercent != 70 || low.Usage != 0.25 ||
		low.WeeklyUsage != 0.4 || low.OwnerCPUPercent != 50 || low.Agents == nil || low.Stacks == nil {
		t.Errorf("report = %+v", low)
	}
	m.m.FreeMemory = 12 * gib
	high, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if high.Affordable <= low.Affordable {
		t.Errorf("affordable with more memory %d; want more than %d", high.Affordable, low.Affordable)
	}
	procs.cpu = 650 // the owner starts a heavy build of their own
	busy, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	procs.cpu = 50
	quiet, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if busy.Affordable >= high.Affordable || quiet.Affordable != high.Affordable {
		t.Errorf("affordable quiet %d, owner busy %d, quiet again %d; want fewer while busy, then back", high.Affordable, busy.Affordable, quiet.Affordable)
	}
}

// A reading that fails says why; Docker and the disk that cannot be read
// are left out rather than failing the report.
func TestAWorkersReadingThatFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := reading(&workerMachine{err: errors.New("no vm_stat")}, &fakeProcs{})
	if _, err := w.read(ctx, "ann-mbp"); err == nil {
		t.Error("a machine that cannot be read was reported")
	}
	w = reading(&workerMachine{m: capacity.Machine{FreeMemory: 4 * gib, CPUIdle: capacity.Unknown}}, &fakeProcs{})
	w.docker = func(context.Context) (resources.DockerMemory, error) {
		return resources.DockerMemory{}, errors.New("no docker")
	}
	w.disk = func(context.Context) (disk.Space, error) { return disk.Space{}, errors.New("no df") }
	r, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if r.DockerLimitMB != 0 || r.DiskFreeMB != 0 || r.CPUIdle != capacity.Unknown {
		t.Errorf("report = %+v; want no Docker, no disk and CPU idle unknown", r)
	}
}

type sentReports struct {
	mu  sync.Mutex
	got []workerproto.Resources
}

func (s *sentReports) SendResources(_ context.Context, r *workerproto.Resources) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, *r)
	return nil
}

func (s *sentReports) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.got)
}

func TestStartResourceReportsSendsUntilStopped(t *testing.T) {
	t.Parallel()
	sent := &sentReports{}
	w := reading(&workerMachine{m: capacity.Machine{FreeMemory: 4 * gib}}, &fakeProcs{})
	stop := w.start(context.Background(), "ann-mbp", sent, time.Millisecond, nil)
	deadline := time.Now().Add(5 * time.Second)
	for sent.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stop()
	n := sent.count()
	if n < 2 {
		t.Fatalf("sent %d reports; want them every interval", n)
	}
	time.Sleep(10 * time.Millisecond)
	if sent.count() != n {
		t.Error("reports went on after stop")
	}
}

// The hook the worker loop plugs its sender into reads this real machine.
func TestStartResourceReportsReadsThisMachine(t *testing.T) {
	t.Parallel()
	sent := &sentReports{}
	src := &fixedSource{s: resources.Sample{Plan: &resources.PlanUsage{Current: 0.3, Weekly: 0.5}}}
	stop := StartResourceReports(context.Background(), "here", sent, src, nil)
	deadline := time.Now().Add(20 * time.Second)
	for sent.count() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if sent.count() < 1 {
		t.Fatal("no report of this machine was sent")
	}
	sent.mu.Lock()
	defer sent.mu.Unlock()
	if r := sent.got[0]; r.Machine != "here" || r.OS != goruntime.GOOS || r.CPUs < 1 || r.MemoryTotalMB <= 0 || r.Usage != 0.3 || r.WeeklyUsage != 0.5 {
		t.Errorf("report = %+v; want this machine's figures and its source's plan usage", r)
	}
}

type fixedSource struct{ s resources.Sample }

func (f *fixedSource) Sample(context.Context) (resources.Sample, error) { return f.s, nil }
func (f *fixedSource) StackPeak(context.Context) int64                  { return 0 }

// On a real server the report's plan usage, agents and stacks are the
// server's own: its plan reading and each running run's latest sample, and
// its measured stack peak the largest of its running runs' repos.
func TestTheServerIsAWorkersSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	s := resources.Sample{RunID: f.run.ID, Plan: &resources.PlanUsage{Current: 0.2, Weekly: 0.1},
		Tickets: []resources.TicketUsage{{Ticket: "DEV-29", Usage: resources.Usage{CPUPercent: 90}, Stack: resources.Usage{MemoryBytes: 2 * gib}}},
		Agents:  []resources.AgentUsage{{Agent: "builder-DEV-29", Ticket: "DEV-29", Usage: resources.Usage{CPUPercent: 70, MemoryBytes: gib}}}}
	body, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: resources.EventSampled, Subject: "run", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecordStackPeak(ctx, "o/r", "one", 3*gib); err != nil {
		t.Fatal(err)
	}
	f.b.planUsage.Reading() // starts the server's plan read
	f.b.planUsage.wait()
	got, err := f.b.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan == nil || got.Plan.Weekly != 0.38 || got.Plan.Current < 0.38 {
		t.Errorf("plan = %+v; want the server's reading, 38%% weekly", got.Plan)
	}
	if len(got.Tickets) != 1 || got.Tickets[0].Stack.MemoryBytes != 2*gib || len(got.Agents) != 1 {
		t.Errorf("tickets %+v, agents %+v; want the running run's DEV-29 and its builder", got.Tickets, got.Agents)
	}
	if n := f.b.StackPeak(ctx); n != 3*gib {
		t.Errorf("stack peak %d; want o/r's measured 3 GiB", n)
	}
	w := reading(&workerMachine{m: capacity.Machine{FreeMemory: 8 * gib, CPUIdle: 50}}, &fakeProcs{})
	w.sample, w.stackPeak = f.b.Sample, f.b.StackPeak
	r, err := w.read(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if r.WeeklyUsage != 0.38 || len(r.Stacks) != 1 || len(r.Agents) != 1 || r.SlotsBusy != 1 {
		t.Errorf("report = %+v; want the server's usage, agents and stacks", r)
	}
}
