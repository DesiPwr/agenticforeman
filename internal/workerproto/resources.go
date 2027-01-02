package workerproto

import "time"

// KindResources is a worker's report of its resources.
const KindResources Kind = "resources"

// The power a machine runs on.
const (
	PowerMains   = "mains"
	PowerBattery = "battery"
	PowerUnknown = "unknown"
)

// Resources is one report of a worker machine's resources, sent about
// every 30 seconds: memory, CPU, free disk, Docker's memory
// limit and use, afm's own agents and stacks with each one's share, its
// power, when it last woke from sleep, its owner's plan usage as a
// fraction, and how many agents and stacks it can afford now, by the
// rules afm uses for its own machine.
//
// A worker sends it in place of Figures: it holds every figure Figures
// does, and the conductor keeps those as the machine's Figures history
// (FiguresOf), so the two never disagree.
//
// It carries figures only. Agents and stacks are named by afm's agent
// names and ticket keys, and checks by the start of their lease; no file
// name, other program or anything else from the machine is sent, and
// decoding refuses any field not here.
type Resources struct {
	Machine string    `json:"machine"`
	At      time.Time `json:"at"`
	CPUs    int       `json:"cpus"`
	Load    float64   `json:"load"`
	// OS is the worker's platform as Go names it (darwin, linux), which
	// decides whether its CPU idle or its load average is checked; "" from
	// an older worker, whose reports have none. It is left out when empty,
	// so those reports still read and the message keeps its version.
	OS string `json:"os,omitempty"`
	// CPUIdle is a percent; -1 when it could not be read.
	CPUIdle          float64 `json:"cpu_idle"`
	MemoryTotalMB    int     `json:"memory_total_mb"`
	MemoryFreeMB     int     `json:"memory_free_mb"`
	DiskFreeMB       int     `json:"disk_free_mb"`
	DockerDiskFreeMB int     `json:"docker_disk_free_mb"`
	// DockerLimitMB and DockerUsedMB are both 0 when Docker was not read.
	DockerLimitMB int     `json:"docker_limit_mb"`
	DockerUsedMB  int     `json:"docker_used_mb"`
	Agents        []Share `json:"agents"`
	Stacks        []Share `json:"stacks"`
	// Checks are what the in-stack checks running under a lease use of
	// DockerUsedMB, read with it. It is left out when none runs, and by an
	// older worker, whose checks are then held at their whole peaks.
	Checks []CheckMemory `json:"checks,omitempty"`
	// Power is PowerMains, PowerBattery or PowerUnknown; BatteryPercent is
	// -1 when unknown.
	Power          string `json:"power"`
	BatteryPercent int    `json:"battery_percent"`
	// WokeAt is when the machine last woke from sleep, zero when no sleep
	// was seen since the worker started.
	WokeAt time.Time `json:"woke_at"`
	// OwnerCPUPercent is the CPU the owner's own work uses: the machine's
	// less afm's agents and stacks, in percent of one CPU.
	OwnerCPUPercent float64 `json:"owner_cpu_percent"`
	// Usage is the plan's highest window not yet reset and WeeklyUsage its
	// seven-day window, each 0 to 1, never the account behind them.
	Usage       float64 `json:"usage"`
	WeeklyUsage float64 `json:"weekly_usage"`
	SlotsBusy   int     `json:"slots_busy"`
	// RoundTripMS is how long the worker's previous report took to be
	// answered, 0 for its first.
	RoundTripMS int `json:"round_trip_ms"`
	// Affordable is the agents and stacks the machine can afford now, the
	// busy ones included.
	Affordable int `json:"affordable"`
}

// Kind is resources.
func (*Resources) Kind() Kind { return KindResources }

// FiguresOf is the Figures a resources report holds, field for field.
func FiguresOf(r *Resources) Figures {
	return Figures{Machine: r.Machine, At: r.At, SlotsBusy: r.SlotsBusy, Load: r.Load, MemoryFreeMB: r.MemoryFreeMB,
		DiskFreeMB: r.DiskFreeMB, Usage: r.Usage, RoundTripMS: r.RoundTripMS}
}

// Share is one of afm's agents or stacks on the machine and what it uses.
// Name is the agent's name or the stack's ticket key, nothing else.
type Share struct {
	Name       string  `json:"name"`
	CPUPercent float64 `json:"cpu_percent"`
	MemoryMB   int     `json:"memory_mb"`
}

// CheckMemory is one running in-stack check's container and the memory it
// uses. Lease is the start of the lease it runs under, as its stack's name
// holds it: the worker may serve other conductors, whose tickets are not
// named to this one.
type CheckMemory struct {
	Lease    string `json:"lease"`
	MemoryMB int    `json:"memory_mb"`
}
