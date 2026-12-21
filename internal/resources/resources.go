// Package resources says what is using the machine: CPU and resident memory
// for each running agent's process group, each ticket's Compose stack, and
// the machine as a whole. A run samples them on a timer; each sample is an
// event on the run's stream, so the latest values and a run's peaks are read
// back from the store.
package resources

import (
	"cmp"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/github"
)

// EventSampled is the kind of event each sample is recorded as. Its subject
// is "run" and its body the Sample as JSON.
const EventSampled = "resources_sampled"

// Usage is CPU and resident memory. CPUPercent is a percent of one CPU, so
// 250 is two and a half CPUs.
type Usage struct {
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryBytes int64   `json:"memory_bytes"`
}

func (u Usage) plus(v Usage) Usage {
	return Usage{CPUPercent: u.CPUPercent + v.CPUPercent, MemoryBytes: u.MemoryBytes + v.MemoryBytes}
}

// Machine is the machine's size and what every process on it uses, summed.
// MemoryTotalBytes is zero when the OS would not say. Docker is its limit
// and use, nil for a run with no stack or when Docker would not say. Disk
// is free space on the host and in Docker, nil when not read.
type Machine struct {
	CPUs             int           `json:"cpus"`
	MemoryTotalBytes int64         `json:"memory_total_bytes"`
	Docker           *DockerMemory `json:"docker,omitempty"`
	Disk             *disk.Space   `json:"disk,omitempty"`
	Usage
}

// AgentUsage is one agent turn's process group. Agent is its hub name, or
// its role for an agent with none, such as a reviewer.
type AgentUsage struct {
	Agent  string `json:"agent"`
	Role   string `json:"role"`
	Ticket string `json:"ticket,omitempty"`
	PGID   int    `json:"pgid"`
	Usage
}

// TicketUsage is one ticket's agents and Compose stack; Usage is the two
// together.
type TicketUsage struct {
	Ticket  string `json:"ticket"`
	Project string `json:"project,omitempty"`
	Agents  Usage  `json:"agents"`
	Stack   Usage  `json:"stack"`
	Usage
	// The stack's health and its in-stack checks' latest results, as the
	// run records them now, not as sampled.
	StackHealth string       `json:"stack_health,omitempty"`
	StackReason string       `json:"stack_reason,omitempty"`
	StackChecks []StackCheck `json:"stack_checks,omitempty"`
}

// StackCheck is the latest result of one command run inside a ticket's
// stack: a run's in-stack check, or one test an agent asked for. By is the
// gate or the agent's role.
type StackCheck struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	By      string        `json:"by"`
	Passed  bool          `json:"passed"`
	Exit    int           `json:"exit"`
	Output  string        `json:"output,omitempty"`
	Took    time.Duration `json:"took"`
	At      time.Time     `json:"at"`
}

// PlanUsage is the plan's usage, 0 to 1, as the run's turns and the /usage
// probe last saw it: the highest window not yet reset, the seven-day
// window, and every window the CLI reported, by name.
//
// GET /resources sets the rest from the server's own /usage read, and
// Weekly is then that read's figure. At is when it was taken and ResetsAt
// when its week resets. Reading is true when there is no current figure,
// none read yet or last week's, and one is being read. Failed is why the
// latest read failed; Weekly is then the last good figure, as old as At.
type PlanUsage struct {
	Current  float64      `json:"current"`
	Weekly   float64      `json:"weekly"`
	Windows  []PlanWindow `json:"windows"`
	At       time.Time    `json:"at,omitzero"`
	ResetsAt time.Time    `json:"resets_at,omitzero"`
	Reading  bool         `json:"reading,omitempty"`
	Failed   string       `json:"failed,omitempty"`
}

// Sample is one reading of a run's agents and stacks, of the machine, and of
// the plan's usage, heaviest memory first. Plan is nil until a turn or the
// probe has reported plan usage. GET /resources answers a run with no
// sample yet, or a server with no run, with Plan alone and no At.
type Sample struct {
	RunID   int64         `json:"run_id"`
	At      time.Time     `json:"at,omitzero"`
	Machine Machine       `json:"machine"`
	Tickets []TicketUsage `json:"tickets"`
	Agents  []AgentUsage  `json:"agents"`
	Plan    *PlanUsage    `json:"plan,omitempty"`
	// GitHub is the server's GitHub calls in the last hour and the REST
	// allowance left, as the server counts them when asked; never stored.
	GitHub *github.Usage `json:"github,omitempty"`
}

// TicketPeak is a ticket's highest and average readings over the samples it
// appeared in.
type TicketPeak struct {
	Ticket     string  `json:"ticket"`
	Samples    int     `json:"samples"`
	PeakCPU    float64 `json:"peak_cpu_percent"`
	AvgCPU     float64 `json:"avg_cpu_percent"`
	PeakMemory int64   `json:"peak_memory_bytes"`
	AvgMemory  int64   `json:"avg_memory_bytes"`
}

// RunResources is every ticket's peaks over a run, highest peak memory
// first.
type RunResources struct {
	RunID   int64        `json:"run_id"`
	Samples int          `json:"samples"`
	Tickets []TicketPeak `json:"tickets"`
}

// Summarise is each ticket's peaks and averages over samples. Averages are
// over the samples a ticket appeared in, which are the ones it was running in.
func Summarise(runID int64, samples []Sample) RunResources {
	type sums struct {
		peak TicketPeak
		cpu  float64
		mem  int64
	}
	by := map[string]*sums{}
	for _, s := range samples {
		for _, t := range s.Tickets {
			x := by[t.Ticket]
			if x == nil {
				x = &sums{peak: TicketPeak{Ticket: t.Ticket}}
				by[t.Ticket] = x
			}
			x.peak.Samples++
			x.peak.PeakCPU = max(x.peak.PeakCPU, t.CPUPercent)
			x.peak.PeakMemory = max(x.peak.PeakMemory, t.MemoryBytes)
			x.cpu += t.CPUPercent
			x.mem += t.MemoryBytes
		}
	}
	out := RunResources{RunID: runID, Samples: len(samples), Tickets: []TicketPeak{}}
	for _, x := range by {
		x.peak.AvgCPU = x.cpu / float64(x.peak.Samples)
		x.peak.AvgMemory = x.mem / int64(x.peak.Samples)
		out.Tickets = append(out.Tickets, x.peak)
	}
	slices.SortFunc(out.Tickets, func(a, b TicketPeak) int {
		return cmp.Or(cmp.Compare(b.PeakMemory, a.PeakMemory), cmp.Compare(a.Ticket, b.Ticket))
	})
	return out
}

func sortTickets(ts []TicketUsage) {
	slices.SortFunc(ts, func(a, b TicketUsage) int {
		return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.Ticket, b.Ticket))
	})
}

func sortAgents(as []AgentUsage) {
	slices.SortFunc(as, func(a, b AgentUsage) int {
		return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.Agent, b.Agent))
	})
}
