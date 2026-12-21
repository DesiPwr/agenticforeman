package capacity

import (
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// DefaultAgentCPU is the CPU, in percent of one CPU, one agent and its
// stack are expected to need, so a machine with 8 CPUs the owner leaves
// free affords 8.
const DefaultAgentCPU = 100

// Names of the limits that bind what a machine affords, as Afford.By
// gives them.
const (
	AffordMemory = "memory"
	AffordDocker = "docker"
	AffordCPU    = "cpu"
	AffordDisk   = "disk"
	AffordUsage  = "usage"
)

// Figures are a machine's readings as the capacity rules see them:
// a worker works out what it affords from its own, and the conductor
// checks a worker's before handing it work. FreeMemory and CPUIdle may be
// Unknown; Docker is nil when Docker was not read; DiskLow says why the
// disk has no room, "" when it has. OwnerCPU is what the owner's own work
// uses, in percent of one CPU; Busy is afm's agents running there now.
type Figures struct {
	CPUs       int
	FreeMemory int64
	Load       float64
	CPUIdle    float64
	OwnerCPU   float64
	Docker     *DockerMemory
	DiskLow    string
	Usage      float64
	Weekly     float64
	Busy       int
}

// FiguresFrom reads a worker's report as Figures, its disk checked against
// l.
func FiguresFrom(r *workerproto.Resources, l disk.Limits) Figures {
	f := Figures{CPUs: r.CPUs, FreeMemory: int64(r.MemoryFreeMB) << 20, Load: r.Load, CPUIdle: r.CPUIdle,
		OwnerCPU: r.OwnerCPUPercent, Usage: r.Usage, Weekly: r.WeeklyUsage, Busy: r.SlotsBusy}
	if r.DockerLimitMB > 0 {
		f.Docker = &DockerMemory{Total: int64(r.DockerLimitMB) << 20, Used: int64(r.DockerUsedMB) << 20}
	}
	f.DiskLow = l.Low(spaceOf(r))
	return f
}

func spaceOf(r *workerproto.Resources) disk.Space {
	return disk.Space{HostFree: int64(r.DiskFreeMB) << 20, DockerFree: int64(r.DockerDiskFreeMB) << 20, Docker: r.DockerDiskFreeMB > 0}
}

// Afford is how many agents and stacks a machine can afford now, the busy
// ones included, the limit that binds it and why.
type Afford struct {
	Total int    `json:"total"`
	By    string `json:"by"`
	Why   string `json:"why"`
}

// Afford works out what f affords by the rules afm uses for its own
// machine: plan usage and a low disk allow nothing new; memory allows what
// fits over the floor, a sandbox each; Docker what fits under its margin,
// a stack each at the larger of its stated and measured peak; CPU what
// the owner's own work leaves, DefaultAgentCPU each. The least wins.
func (l Limits) Afford(f Figures) Afford {
	busy := max(f.Busy, 0)
	switch {
	case f.Usage >= l.UsageMax || f.Weekly >= l.WeeklyCap:
		return Afford{Total: busy, By: AffordUsage, Why: fmt.Sprintf("plan usage %.0f%% is at or over %.0f%%", f.Usage*100, l.UsageMax*100)}
	case f.DiskLow != "":
		return Afford{Total: busy, By: AffordDisk, Why: f.DiskLow}
	}
	var options []Afford
	if f.FreeMemory != Unknown && l.SandboxMemory > 0 {
		n := busy + int(max(f.FreeMemory-l.MemoryFloor, 0)/l.SandboxMemory)
		options = append(options, Afford{Total: n, By: AffordMemory, Why: fmt.Sprintf("%s free over a floor of %s, %s a sandbox",
			resources.FormatBytes(f.FreeMemory), resources.FormatBytes(l.MemoryFloor), resources.FormatBytes(l.SandboxMemory))})
	}
	if f.Docker != nil && l.stackNeed() > 0 {
		room := f.Docker.Total - f.Docker.Used - l.DockerMargin
		n := busy + int(max(room, 0)/l.stackNeed())
		options = append(options, Afford{Total: n, By: AffordDocker, Why: fmt.Sprintf("Docker has %s left over its margin of %s, %s a stack",
			resources.FormatBytes(max(room, 0)), resources.FormatBytes(l.DockerMargin), resources.FormatBytes(l.stackNeed()))})
	}
	if f.CPUs > 0 {
		n := int(max(float64(f.CPUs)*100-f.OwnerCPU, 0) / DefaultAgentCPU)
		options = append(options, Afford{Total: n, By: AffordCPU, Why: fmt.Sprintf("%d CPUs, the owner's own work using %.0f%% of one",
			f.CPUs, f.OwnerCPU)})
	}
	if len(options) == 0 {
		return Afford{Total: busy, Why: "no figure to afford more by"}
	}
	return slices.MinFunc(options, func(a, b Afford) int { return a.Total - b.Total })
}

// CheckFigures runs the usual checks on a machine's figures for one more
// agent, with starting handed it since they were read: plan usage, disk,
// memory, Docker and CPU. Slots, not live sandboxes, limit a worker, so
// sandboxes are not checked here.
func (l Limits) CheckFigures(f Figures, starting int) Verdict {
	r := Reading{FreeMemory: f.FreeMemory, Load: f.Load, CPUIdle: f.CPUIdle, Usage: f.Usage, Weekly: f.Weekly, Docker: f.Docker}
	if f.DiskLow != "" {
		if v := l.Check(Reading{FreeMemory: Unknown, Load: Unknown, CPUIdle: Unknown, Usage: f.Usage, Weekly: f.Weekly}, 0, 0); !v.OK() {
			return v
		}
		return Verdict{Check: CheckDisk, Reason: f.DiskLow}
	}
	return l.Check(r, 0, starting)
}

// WorkerSlots are the slots a worker is handed: the lower of what the
// operator approved and what it affords now, never under none.
func WorkerSlots(approved, affordable int) int {
	return max(min(approved, affordable), 0)
}

// TotalSlots are how many tickets build at once: the conductor's own and
// each worker's, since limits count per machine.
func TotalSlots(conductor int, workers ...int) int {
	total := conductor
	for _, w := range workers {
		total += w
	}
	return total
}

// Figures an Alert names.
const (
	AlertDisk   = "disk"
	AlertMemory = "memory"
	AlertDocker = "docker"
)

// Alert is one figure of a machine under its limit, in bytes.
type Alert struct {
	Figure string `json:"figure"`
	Value  int64  `json:"value"`
	Limit  int64  `json:"limit"`
	Text   string `json:"text"`
}

// Alerts are r's figures under their limits, disk, memory then Docker: the
// host disk under the room a new stack needs, free memory under the floor,
// and Docker's room under its margin.
func (l Limits) Alerts(r *workerproto.Resources, dl disk.Limits) []Alert {
	dl = dl.WithDefaults()
	s := spaceOf(r)
	var out []Alert
	add := func(figure, what string, value, limit int64) {
		out = append(out, Alert{Figure: figure, Value: value, Limit: limit, Text: fmt.Sprintf("%s: %s is %s, under its limit of %s",
			r.Machine, what, resources.FormatBytes(max(value, 0)), resources.FormatBytes(limit))})
	}
	if s.HostFree < dl.HostMin {
		add(AlertDisk, "free disk", s.HostFree, dl.HostMin)
	}
	if free := int64(r.MemoryFreeMB) << 20; free < l.MemoryFloor {
		add(AlertMemory, "free memory", free, l.MemoryFloor)
	}
	if r.DockerLimitMB > 0 {
		if room := int64(r.DockerLimitMB-r.DockerUsedMB) << 20; room < l.DockerMargin {
			add(AlertDocker, "Docker's free memory", room, l.DockerMargin)
		}
	}
	return out
}

// SuggestWindow is how long a worker's affordable number must stay above
// or below its approved slots before afm suggests changing them.
const SuggestWindow = 24 * time.Hour

// SlotPoint is what a worker afforded at one time.
type SlotPoint struct {
	At         time.Time
	Affordable int
}

// SlotSuggestion is a change to a worker's approved slots, from and to,
// the time its figures have held since, and why.
type SlotSuggestion struct {
	From  int       `json:"from"`
	To    int       `json:"to"`
	Since time.Time `json:"since"`
	Why   string    `json:"why"`
}

// SuggestSlots suggests raising or lowering approved slots when every
// point over the window up to now, from the last one at or before its
// start, was above them (to the least seen) or below them (to the most
// seen). Points must be oldest first.
func SuggestSlots(points []SlotPoint, approved int, now time.Time, window time.Duration) (SlotSuggestion, bool) {
	start := now.Add(-window)
	first := -1
	for i, p := range points {
		if !p.At.After(start) {
			first = i
		}
	}
	if first < 0 {
		return SlotSuggestion{}, false
	}
	held := points[first:]
	lo := slices.MinFunc(held, func(a, b SlotPoint) int { return a.Affordable - b.Affordable }).Affordable
	hi := slices.MaxFunc(held, func(a, b SlotPoint) int { return a.Affordable - b.Affordable }).Affordable
	s := SlotSuggestion{From: approved, Since: held[0].At}
	switch {
	case lo > approved:
		s.To = lo
		s.Why = fmt.Sprintf("it could afford between %d and %d for %s, above the %d approved", lo, hi, hours(window), approved)
	case hi < approved:
		s.To = hi
		s.Why = fmt.Sprintf("it could afford only between %d and %d for %s, below the %d approved", lo, hi, hours(window), approved)
	default:
		return SlotSuggestion{}, false
	}
	return s, true
}

func hours(d time.Duration) string {
	return fmt.Sprintf("%.0f hours", d.Hours())
}
