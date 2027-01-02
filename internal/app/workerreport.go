package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	goruntime "runtime"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ResourceSender delivers a worker's report to its conductor.
// How the worker signs in and reaches the conductor is the sender's: the
// parts that connect machines plug theirs in here.
type ResourceSender interface {
	SendResources(ctx context.Context, r *workerproto.Resources) error
}

// ResourceSource is what a worker's report reads beyond the machine:
// afm's running agents and stacks and its plan usage, and the largest
// ticket stack the machine measured, 0 for none. afm serve's backend is
// one.
type ResourceSource interface {
	Sample(ctx context.Context) (resources.Sample, error)
	StackPeak(ctx context.Context) int64
}

// StartResourceReports reports this machine's resources, with src's
// agents, stacks and plan usage, as machine to send, now and every 30
// seconds, until stop is called or ctx ends. A nil src reports the machine
// alone.
func StartResourceReports(ctx context.Context, machine string, send ResourceSender, src ResourceSource, log *slog.Logger) (stop func()) {
	return StartResourceReportsEvery(ctx, machine, send, src, capacity.DefaultReportEvery, log)
}

// StartResourceReportsEvery is StartResourceReports at another interval,
// as the e2e suite's worker reports every second.
func StartResourceReportsEvery(ctx context.Context, machine string, send ResourceSender, src ResourceSource, every time.Duration,
	log *slog.Logger) (stop func()) {
	return systemReading(log).from(src).start(ctx, machine, send, every, log)
}

// from has w read src too.
func (w workerReading) from(src ResourceSource) workerReading {
	if src != nil {
		w.sample, w.stackPeak = src.Sample, src.StackPeak
	}
	return w
}

// workerReading reads this machine for its report: memory, load and CPU,
// the processes' CPU, Docker's memory, the disk, power, plan usage, and
// afm's own agents and stacks. Only figures leave it.
type workerReading struct {
	machine     capacity.MachineReader
	procs       resources.ProcessReader
	goos        string
	cpus        int
	memoryTotal func(ctx context.Context) int64
	docker      func(ctx context.Context) (resources.DockerMemory, error)
	disk        func(ctx context.Context) (disk.Space, error)
	power       func(ctx context.Context) (string, int)
	// sample is afm's running agents and stacks and its plan usage; nil
	// reads none.
	sample func(ctx context.Context) (resources.Sample, error)
	// peak is the largest stack these readings have seen, and stackPeak
	// the largest the machine measured before; nil reads none.
	peak      *stackPeak
	stackPeak func(ctx context.Context) int64
	log       *slog.Logger
}

func systemReading(log *slog.Logger) workerReading {
	home, _ := os.UserHomeDir()
	return workerReading{
		machine: capacity.System{CPU: &capacity.CPUMeter{}}, procs: resources.PS{}, goos: goruntime.GOOS, cpus: goruntime.NumCPU(),
		memoryTotal: resources.MemoryTotal, docker: resources.Docker{}.Memory,
		disk: disk.Reader{Path: home, Log: log}.Read, power: resources.Power, peak: &stackPeak{}, log: log,
	}
}

// stackPeak is the largest stack seen, kept across readings.
type stackPeak struct {
	mu sync.Mutex
	n  int64
}

// see keeps n when it is the largest yet, and returns the largest.
func (p *stackPeak) see(n int64) int64 {
	if p == nil {
		return n
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n = max(p.n, n)
	return p.n
}

func (w workerReading) start(ctx context.Context, machine string, send ResourceSender, every time.Duration, log *slog.Logger) func() {
	ctx, cancel := context.WithCancel(ctx)
	r := &capacity.Reporter{Every: every, Log: log, Send: send.SendResources,
		Read: func(ctx context.Context) (*workerproto.Resources, error) { return w.read(ctx, machine) }}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// read takes one reading of the machine as machine's report, with what it
// affords now by afm's own rules.
func (w workerReading) read(ctx context.Context, machine string) (*workerproto.Resources, error) {
	m, err := w.machine.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read this machine's memory and load: %w", err)
	}
	r := &workerproto.Resources{Machine: machine, OS: w.goos, CPUs: w.cpus, Load: m.Load, CPUIdle: m.CPUIdle, MemoryFreeMB: int(m.FreeMemory >> 20),
		MemoryTotalMB: int(w.memoryTotal(ctx) >> 20), BatteryPercent: -1, Power: workerproto.PowerUnknown}
	if r.Power, r.BatteryPercent = w.power(ctx); r.Power == "" {
		r.Power = workerproto.PowerUnknown
	}
	if d, err := w.docker(ctx); err == nil {
		r.DockerLimitMB, r.DockerUsedMB = int(d.TotalBytes>>20), int(d.UsedBytes>>20)
		r.Checks = leasedChecks(d)
	}
	if s, err := w.disk(ctx); err == nil {
		r.DiskFreeMB = int(s.HostFree >> 20)
		if s.Docker {
			r.DockerDiskFreeMB = int(s.DockerFree >> 20)
		}
	}
	afm, largest, err := w.shares(ctx, r)
	if err != nil {
		return nil, err
	}
	if r.OwnerCPUPercent, err = w.ownerCPU(ctx, afm); err != nil {
		return nil, err
	}
	if w.stackPeak != nil {
		largest = max(largest, w.stackPeak(ctx))
	}
	r.Affordable = workerLimits(r.OS, r.CPUs, w.peak.see(largest)).Afford(capacity.FiguresFrom(r, disk.Limits{})).Total
	return r, nil
}

// leasedChecks are the in-stack checks in d that run under a lease, this
// worker's work for a conductor. Any other afm's on the machine are left
// out, as they are not the conductor's.
func leasedChecks(d resources.DockerMemory) []workerproto.CheckMemory {
	var out []workerproto.CheckMemory
	for _, c := range checksIn(d) {
		if tag, ok := worker.LeaseTagOf(c.Stack); ok {
			out = append(out, workerproto.CheckMemory{Lease: tag, MemoryMB: int(c.Used >> 20)})
		}
	}
	return out
}

// shares fills r's agents, stacks and plan usage, and returns the CPU afm
// uses and its largest stack now.
func (w workerReading) shares(ctx context.Context, r *workerproto.Resources) (float64, int64, error) {
	r.Agents, r.Stacks = []workerproto.Share{}, []workerproto.Share{}
	if w.sample == nil {
		return 0, 0, nil
	}
	s, err := w.sample(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read afm's agents, stacks and plan usage: %w", err)
	}
	if s.Plan != nil {
		r.Usage, r.WeeklyUsage = s.Plan.Current, s.Plan.Weekly
	}
	r.Agents, r.Stacks = resources.Shares(s)
	r.SlotsBusy = len(s.Tickets)
	cpu, largest := 0.0, int64(0)
	for _, t := range s.Tickets {
		cpu += t.CPUPercent
		largest = max(largest, t.Stack.MemoryBytes)
	}
	return cpu, largest, nil
}

// ownerCPU is the CPU the owner's own work uses: every process's, less
// afm's.
func (w workerReading) ownerCPU(ctx context.Context, afm float64) (float64, error) {
	procs, err := w.procs.Processes(ctx)
	if err != nil {
		return 0, fmt.Errorf("read the machine's CPU: %w", err)
	}
	total := 0.0
	for _, p := range procs {
		total += p.CPUPercent
	}
	return max(total-afm, 0), nil
}
