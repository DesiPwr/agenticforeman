// Package capacity decides whether the machine has room for one more agent
// and its sandbox: plan usage, free memory, load average and live sandboxes,
// each against a limit.
package capacity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"
)

// Names of the checks, as a failed Verdict gives them.
const (
	CheckWeekly    = "weekly"    // the plan's weekly usage is over its cap: the run stops
	CheckUsage     = "usage"     // plan usage is at or over the threshold
	CheckMemory    = "memory"    // free memory would fall under the floor
	CheckLoad      = "load"      // the load average is at or over the cap
	CheckCPU       = "cpu"       // CPU idle is under the floor
	CheckSandboxes = "sandboxes" // live sandboxes are at max_sandbox
)

// Defaults for limits left at zero. A Compose stack peaked at about 600 MB
// under a full suite; the builder's own process needs room too.
const (
	DefaultMaxSandbox    = 4
	DefaultMemoryFloor   = 1 << 30   // 1 GiB kept free for the operator
	DefaultSandboxMemory = 600 << 20 // 600 MiB for each new sandbox
	DefaultUsageMax      = 0.8
	DefaultWeeklyCap     = 0.95
	// DefaultDarwinIdleFloor is the CPU idle floor, in percent, of a run
	// on macOS that sets neither a floor nor a load cap: the load average
	// there reads busy while the CPU is free.
	DefaultDarwinIdleFloor = 25
)

// IdleFloor is the CPU idle floor in force on goos for a run that sets
// floor, turns it off with off, or sets loadCap, and whether it is the
// platform's default because the run sets none of them. What a run sets
// wins; a floor over zero wins over the load cap.
func IdleFloor(goos string, floor float64, off bool, loadCap float64) (inForce float64, isDefault bool) {
	switch {
	case floor > 0:
		return floor, false
	case off || loadCap > 0:
		return 0, false
	case goos == "darwin":
		return DefaultDarwinIdleFloor, true
	}
	return 0, true
}

// Unknown marks a reading that could not be taken; its check is skipped.
const Unknown = -1

// Limits are what a new agent must stay within.
type Limits struct {
	MemoryFloor   int64   // bytes that must stay free after the new sandbox
	SandboxMemory int64   // bytes one new sandbox is expected to take
	LoadCap       float64 // the 5-minute load average must be under this
	// CPUIdleFloor, a percent, holds new agents while CPU idle is under it;
	// zero turns it off. When set, LoadCap is not checked: on macOS the load
	// average counts threads waiting on disk and Docker's VM, so it reads
	// busy while the CPU is free.
	CPUIdleFloor float64
	MaxSandbox   int     // live sandboxes must be under this
	UsageMax     float64 // plan usage (0 to 1) must be under this
	WeeklyCap    float64 // weekly plan usage at or over this stops the run
	StackMemory  int64   // bytes one ticket's stack takes at its peak; zero takes SandboxMemory
	DockerMargin int64   // bytes that must stay free in Docker after the new stack
}

// WithDefaults fills in limits left at zero. The load cap defaults to the
// number of CPUs, so a fully busy machine takes no more.
func (l Limits) WithDefaults(cpus int) Limits {
	if l.MaxSandbox == 0 {
		l.MaxSandbox = DefaultMaxSandbox
	}
	if l.LoadCap == 0 {
		l.LoadCap = float64(cpus)
	}
	if l.MemoryFloor == 0 {
		l.MemoryFloor = DefaultMemoryFloor
	}
	if l.SandboxMemory == 0 {
		l.SandboxMemory = DefaultSandboxMemory
	}
	if l.UsageMax == 0 {
		l.UsageMax = DefaultUsageMax
	}
	if l.WeeklyCap == 0 {
		l.WeeklyCap = DefaultWeeklyCap
	}
	if l.DockerMargin == 0 {
		l.DockerMargin = DefaultDockerMargin
	}
	return l
}

// Reading is the machine and the plan as they are now. A field set to
// Unknown is not checked.
type Reading struct {
	FreeMemory int64         // bytes available without swapping
	Load       float64       // 5-minute load average, already smoothed by the OS
	CPUIdle    float64       // percent of CPU time idle since the last reading, afm's own counted as idle
	OwnCPU     float64       // percent of the CPU afm's own process used then, which CPUIdle counts as idle
	Usage      float64       // highest plan usage across windows not yet reset, 0 to 1
	Weekly     float64       // the seven-day window's usage, 0 to 1
	Docker     *DockerMemory // nil when the run has no stack, so Docker is not checked
}

// Verdict is the result of checking a reading. Check is empty when every
// check passed; otherwise it names the first that failed, and Reason says
// why in words a person can read. Stop means the run must stop starting
// work for good, not just wait for the next tick.
type Verdict struct {
	Check  string `json:"check,omitempty"`
	Reason string `json:"reason,omitempty"`
	Stop   bool   `json:"stop,omitempty"`
}

// OK reports whether every check passed.
func (v Verdict) OK() bool { return v.Check == "" }

// Check checks a reading for one more agent, in the design's order: usage,
// memory, Docker's memory, load, sandboxes. live is the sandboxes running now; starting is
// how many of them started since the reading's memory could have seen them.
func (l Limits) Check(r Reading, live, starting int) Verdict {
	switch {
	case r.Weekly >= l.WeeklyCap:
		return Verdict{Check: CheckWeekly, Stop: true,
			Reason: fmt.Sprintf("weekly plan usage %.0f%% is at or over its cap of %.0f%%; the run stops", r.Weekly*100, l.WeeklyCap*100)}
	case r.Usage >= l.UsageMax:
		return Verdict{Check: CheckUsage,
			Reason: fmt.Sprintf("plan usage %.0f%% is at or over %.0f%%", r.Usage*100, l.UsageMax*100)}
	}
	if r.FreeMemory != Unknown {
		after := r.FreeMemory - int64(starting+1)*l.SandboxMemory
		if after < l.MemoryFloor {
			return Verdict{Check: CheckMemory,
				Reason: fmt.Sprintf("free memory would be %d MiB after the new sandbox, under the floor of %d MiB", after>>20, l.MemoryFloor>>20)}
		}
	}
	if r.Docker != nil {
		if v := l.checkDocker(*r.Docker, starting); !v.OK() {
			return v
		}
	}
	if v := l.checkCPU(r); !v.OK() {
		return v
	}
	if live >= l.MaxSandbox {
		return Verdict{Check: CheckSandboxes, Reason: fmt.Sprintf("%d live sandboxes, at max_sandbox %d", live, l.MaxSandbox)}
	}
	return Verdict{}
}

// checkCPU checks CPU idle against its floor when one is set and idle was
// read, else the load average against its cap. Either hold says all three
// readings, so a person sees whether the machine is really busy.
func (l Limits) checkCPU(r Reading) Verdict {
	if l.CPUIdleFloor > 0 && r.CPUIdle != Unknown {
		if r.CPUIdle < l.CPUIdleFloor {
			return Verdict{Check: CheckCPU, Reason: fmt.Sprintf("CPU idle %.0f%% is under the floor of %.0f%% (%sload average %s, %s)",
				r.CPUIdle, l.CPUIdleFloor, ownText(r.OwnCPU), loadText(r.Load), memoryText(r.FreeMemory))}
		}
		return Verdict{}
	}
	if r.Load != Unknown && r.Load >= l.LoadCap {
		return Verdict{Check: CheckLoad, Reason: fmt.Sprintf("load average %.2f is at or over the cap of %.2f (%s, %s)",
			r.Load, l.LoadCap, idleText(r.CPUIdle), memoryText(r.FreeMemory))}
	}
	return Verdict{}
}

// ownText says how much of the CPU afm itself used, which the idle reading
// counted as idle, so a person sees afm's own load is not what holds the
// builds back.
func ownText(own float64) string {
	if own <= 0 {
		return ""
	}
	return fmt.Sprintf("afm itself used %.0f%%, counted as idle; ", own)
}

func loadText(load float64) string {
	if load == Unknown {
		return "unknown"
	}
	return fmt.Sprintf("%.2f", load)
}

func idleText(idle float64) string {
	if idle == Unknown {
		return "CPU idle unknown"
	}
	return fmt.Sprintf("CPU %.0f%% idle", idle)
}

func memoryText(free int64) string {
	if free == Unknown {
		return "available memory unknown"
	}
	return fmt.Sprintf("%d MiB available", free>>20)
}

// Machine is what a MachineReader reads. CPUIdle is Unknown when the
// machine's CPU cannot be read.
type Machine struct {
	FreeMemory int64
	Load       float64
	CPUIdle    float64
	OwnCPU     float64 // the part of CPUIdle afm's own process used
}

// MachineReader reads free memory and load. System is one.
type MachineReader interface {
	Read(ctx context.Context) (Machine, error)
}

// PlanUsage reports plan usage as the agents' turns last saw it: the
// highest window not yet reset, and the seven-day window. *claudecli.Runner
// is one.
type PlanUsage interface {
	PlanUsage() (current, weekly float64)
}

// Gate takes a reading and checks it. Without Usage, usage is not checked;
// without Docker, Docker's memory is not. StackPeak, when set, is the
// stack's measured peak, which counts when larger than Limits.StackMemory.
// With Probe, usage is probed before the first check and every ProbeEvery
// (default DefaultProbeEvery) after; a probe that fails is said on Log once.
type Gate struct {
	Limits     Limits
	Machine    MachineReader
	Docker     DockerReader
	Disk       DiskReader // nil checks no disk
	StackPeak  func(ctx context.Context) int64
	Usage      PlanUsage
	Probe      UsageProbe
	ProbeEvery time.Duration
	Log        *slog.Logger
	CPUs       int // the load cap's default; zero is runtime.NumCPU

	mu sync.Mutex // guards Limits once a run may change them

	probeMu      sync.Mutex // held through a probe, so two checks do not both probe
	probedAt     time.Time
	probeFailing bool
	now          func() time.Time // the clock; time.Now when nil
}

// SetMaxSandbox changes the live sandbox cap from the next check on; zero is
// the default.
func (g *Gate) SetMaxSandbox(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Limits.MaxSandbox = cmp.Or(n, DefaultMaxSandbox)
}

// SetUsageLimits changes the plan usage limits from the next check on; zero
// is the default for each.
func (g *Gate) SetUsageLimits(usageMax, weeklyCap float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Limits.UsageMax = cmp.Or(usageMax, DefaultUsageMax)
	g.Limits.WeeklyCap = cmp.Or(weeklyCap, DefaultWeeklyCap)
}

// SetMachineLimits changes the load cap, the memory floor in MiB and the
// CPU idle floor in percent from the next check on. A load cap or memory
// floor of zero is the default; a CPU idle floor of zero turns it off.
func (g *Gate) SetMachineLimits(loadCap float64, memoryFloorMB int, cpuIdleFloor float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Limits.LoadCap = cmp.Or(loadCap, float64(cmp.Or(g.CPUs, runtime.NumCPU())))
	g.Limits.MemoryFloor = cmp.Or(int64(memoryFloorMB)<<20, DefaultMemoryFloor)
	g.Limits.CPUIdleFloor = cpuIdleFloor
}

func (g *Gate) limits() Limits {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Limits
}

// Check reads the machine and the plan and checks them for one more agent.
// A machine afm cannot read is not checked for memory or load; a reading
// that fails for another reason fails the check, with the error as why, so
// nothing starts on a machine whose state is unknown.
func (g *Gate) Check(ctx context.Context, live, starting int) Verdict {
	l := g.limits()
	r := Reading{}
	g.probeIfDue(ctx)
	if g.Usage != nil {
		r.Usage, r.Weekly = g.Usage.PlanUsage()
	}
	if v, low := g.checkDisk(ctx, l, r); low {
		return v
	}
	if err := g.readDocker(ctx, &l, &r); err != nil {
		if v := l.Check(Reading{FreeMemory: Unknown, Load: Unknown, CPUIdle: Unknown, Usage: r.Usage, Weekly: r.Weekly}, live, starting); !v.OK() {
			return v
		}
		return Verdict{Check: CheckDocker, Reason: err.Error()}
	}
	m, err := g.Machine.Read(ctx)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
		r.FreeMemory, r.Load, r.CPUIdle = Unknown, Unknown, Unknown
	case err != nil:
		unknown := Reading{FreeMemory: Unknown, Load: Unknown, CPUIdle: Unknown, Usage: r.Usage, Weekly: r.Weekly, Docker: r.Docker}
		if v := l.Check(unknown, live, starting); !v.OK() {
			return v
		}
		return Verdict{Check: CheckMemory, Reason: fmt.Sprintf("could not read the machine: %v", err)}
	default:
		r.FreeMemory, r.Load, r.CPUIdle, r.OwnCPU = m.FreeMemory, m.Load, m.CPUIdle, m.OwnCPU
	}
	return l.Check(r, live, starting)
}
