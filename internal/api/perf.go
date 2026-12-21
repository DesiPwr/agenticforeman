package api

import "time"

// The steps a ticket's time is split into. Build, checks, QA, review, CI
// and merge are afm working; approval and held are waiting on people;
// stalled is time lost to a stall, held for afm's own reasons; queued is
// waiting for a builder or a QA or reviewer slot once started.
const (
	StepBuild    = "build"
	StepChecks   = "checks"
	StepQA       = "qa"
	StepReview   = "review"
	StepCI       = "ci"
	StepApproval = "approval"
	StepMerge    = "merge"
	StepHeld     = "held"
	StepStalled  = "stalled"
	StepQueued   = "queued"
)

// Steps are every step in the order a ticket goes through them.
var Steps = []string{StepBuild, StepChecks, StepQA, StepReview, StepCI, StepApproval, StepMerge, StepHeld, StepStalled, StepQueued}

// Performance is how fast a run, or an epic's runs, finished its tickets,
// read from the store alone.
//
// From is the first ticket starting to build and To the last merge (the
// last event when nothing merged); both are nil when nothing built.
// Working, WaitingOnPeople and Neither split the wall clock between them:
// a moment is working when any ticket is in a working step, else waiting on
// people when any waits for an approval, a decision, a question or a hold.
// TicketWorking, TicketWaiting and TicketStalled are the same steps summed
// over every ticket. TicketsPerDay is Finished over the working time.
type Performance struct {
	From            *time.Time    `json:"from,omitempty"`
	To              *time.Time    `json:"to,omitempty"`
	WallClock       time.Duration `json:"wall_clock"`
	Working         time.Duration `json:"working"`
	WaitingOnPeople time.Duration `json:"waiting_on_people"`
	Neither         time.Duration `json:"neither"`
	TicketWorking   time.Duration `json:"ticket_working"`
	TicketWaiting   time.Duration `json:"ticket_waiting"`
	TicketStalled   time.Duration `json:"ticket_stalled"`
	Finished        int           `json:"finished"`
	TicketsPerDay   float64       `json:"tickets_per_day"`
	Tickets         []TicketPerf  `json:"tickets"`
	Concurrency     Concurrency   `json:"concurrency"`
	Resources       PerfResources `json:"resources"`
	Stalls          []StallLoss   `json:"stalls"`
}

// TicketPerf is one ticket's time in each step (by Steps' names), from its
// first build to its merge or the run's end, with its slowest step, CI fix
// rounds and agent cost.
type TicketPerf struct {
	Ticket   string                   `json:"ticket"`
	Total    time.Duration            `json:"total"`
	Steps    map[string]time.Duration `json:"steps"`
	Slowest  string                   `json:"slowest,omitempty"`
	CIRounds int                      `json:"ci_rounds"`
	CostUSD  float64                  `json:"cost_usd"`
}

// Concurrency is how many agents ran at once and why builders sat idle.
// Builders and MaxAgents are what the run allowed. AvgAgents and PeakAgents
// are over the resource samples. IdlePlan, IdleCapacity and IdleNoWork are
// shares (0 to 1) of the builders' time over the wall clock spent idle:
// with a ticket held back by the plan's blockers or conflict sets, with one
// waiting for capacity, and with nothing left to start.
type Concurrency struct {
	Builders     int     `json:"builders"`
	MaxAgents    int     `json:"max_agents"`
	AvgAgents    float64 `json:"avg_agents"`
	PeakAgents   int     `json:"peak_agents"`
	IdlePlan     float64 `json:"idle_plan"`
	IdleCapacity float64 `json:"idle_capacity"`
	IdleNoWork   float64 `json:"idle_no_work"`
}

// PerfResources is the machine's size and use over the samples: its CPUs,
// memory and Docker allowance, its peak and average CPU (a percent of one
// CPU) and memory, and each ticket stack's peak memory, highest first.
type PerfResources struct {
	Samples     int         `json:"samples"`
	CPUs        int         `json:"cpus"`
	MemoryBytes int64       `json:"memory_bytes"`
	DockerBytes int64       `json:"docker_bytes"`
	PeakCPU     float64     `json:"peak_cpu_percent"`
	AvgCPU      float64     `json:"avg_cpu_percent"`
	PeakMemory  int64       `json:"peak_memory_bytes"`
	AvgMemory   int64       `json:"avg_memory_bytes"`
	Stacks      []StackPeak `json:"stacks"`
}

// StackPeak is a ticket stack's highest memory over the samples.
type StackPeak struct {
	Ticket     string `json:"ticket"`
	PeakMemory int64  `json:"peak_memory_bytes"`
}

// StallLoss is time a ticket lost stalled, held for afm's own reasons, and
// why: listed apart, so a clean run compares with one that hit bugs.
type StallLoss struct {
	Ticket string        `json:"ticket"`
	Reason string        `json:"reason"`
	Lost   time.Duration `json:"lost"`
}

// EpicPerformance is the performance of every run of an epic, Runs oldest
// first, with Text laid out for a terminal and Markdown as a page to share.
type EpicPerformance struct {
	Epic        string      `json:"epic"`
	Runs        []int64     `json:"runs"`
	Performance Performance `json:"performance"`
	Text        string      `json:"text"`
	Markdown    string      `json:"markdown"`
}
