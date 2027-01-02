package resources

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	goruntime "runtime"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
)

// DefaultInterval is how often a run samples when nothing ticks it sooner.
const DefaultInterval = 30 * time.Second

// Process is one row of the process table.
type Process struct {
	PGID int
	Usage
}

// ProcessReader lists every process on the machine. PS is the real one.
type ProcessReader interface {
	Processes(ctx context.Context) ([]Process, error)
}

// StackReader reads the named Compose projects' containers, summed per
// project. A project with no containers is left out. Docker is the real one.
type StackReader interface {
	Stacks(ctx context.Context, projects []string) (map[string]Usage, error)
}

// EventSink records a sample on the run's event stream.
type EventSink interface {
	AppendSample(ctx context.Context, runID int64, kind, subject, body string) error
}

// Group is a running agent turn's process group.
type Group struct {
	Agent  string
	Role   string
	Ticket string
	PGID   int
}

// Config is what a run's sampler reads and where it records. Stacks and
// Projects are nil for a repo with no Compose stack; Projects maps each of
// the run's tickets to its Compose project.
type Config struct {
	RunID       int64
	Procs       ProcessReader
	Stacks      StackReader
	Agents      func() []Group
	Projects    func(ctx context.Context) (map[string]string, error)
	Events      EventSink
	Plan        func() (current, weekly float64) // plan usage as turns reported it; nil reads none
	Windows     func() []ReportedWindow          // plan usage windows as turns reported them; nil reads none
	Interval    time.Duration                    // default DefaultInterval
	Now         func() time.Time                 // default time.Now
	CPUs        int                              // default the machine's
	MemoryTotal func(context.Context) int64      // default MemoryTotal
	// Docker reads Docker's limit and use; nil reads none. StackPeak is
	// told each time a ticket's stack, named by its Compose project, is
	// larger than that stack was seen before.
	Docker    func(context.Context) (DockerMemory, error)
	StackPeak func(ctx context.Context, stack string, bytes int64)
	// Disk reads free space on the host and in Docker; nil reads none.
	Disk func(context.Context) (disk.Space, error)
	Log  *slog.Logger
}

// Sampler takes a run's readings.
type Sampler struct {
	cfg Config

	mu         sync.Mutex
	memTotal   int64
	taken      int
	stackPeaks map[string]int64 // by Compose project
}

// NewSampler checks cfg and fills in its defaults.
func NewSampler(cfg Config) (*Sampler, error) {
	switch {
	case cfg.RunID <= 0:
		return nil, errors.New("resources: a run id is required")
	case cfg.Procs == nil:
		return nil, errors.New("resources: a process reader is required")
	case cfg.Events == nil:
		return nil, errors.New("resources: an event sink is required")
	}
	cfg.Interval = cmp.Or(cfg.Interval, DefaultInterval)
	cfg.CPUs = cmp.Or(cfg.CPUs, goruntime.NumCPU())
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MemoryTotal == nil {
		cfg.MemoryTotal = MemoryTotal
	}
	if cfg.Agents == nil {
		cfg.Agents = func() []Group { return nil }
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Sampler{cfg: cfg, stackPeaks: map[string]int64{}}, nil
}

// Run samples at once, then every interval, until ctx ends. A failed
// reading is logged and the next tick tries again: readings never stop a
// run.
func (s *Sampler) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	for {
		if _, err := s.Sample(ctx); err != nil && ctx.Err() == nil {
			s.cfg.Log.Warn("sample resources", "run", s.cfg.RunID, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sample takes one reading and records it. With no process table there is
// nothing to record; a failed stack read still records the agents and the
// machine, and is returned.
func (s *Sampler) Sample(ctx context.Context) (Sample, error) {
	procs, err := s.cfg.Procs.Processes(ctx)
	if err != nil {
		return Sample{}, fmt.Errorf("read processes: %w", err)
	}
	out := Sample{RunID: s.cfg.RunID, At: s.cfg.Now(), Machine: s.machine(ctx, procs)}
	tickets := byTicket{}
	out.Agents = s.agents(procs, tickets)
	stackErr := s.stacks(ctx, tickets)
	out.Tickets = tickets.list()
	sortAgents(out.Agents)
	out.Plan = s.plan(out.At)
	dockerErr := s.docker(ctx, &out.Machine)
	diskErr := s.disk(ctx, &out.Machine)
	s.notePeaks(ctx, out.Tickets)
	if err := s.record(ctx, out); err != nil {
		return out, errors.Join(stackErr, dockerErr, diskErr, err)
	}
	return out, errors.Join(stackErr, dockerErr, diskErr)
}

// disk adds free disk space to m, when there is a reader.
func (s *Sampler) disk(ctx context.Context, m *Machine) error {
	if s.cfg.Disk == nil {
		return nil
	}
	d, err := s.cfg.Disk(ctx)
	if err != nil {
		return fmt.Errorf("read free disk space: %w", err)
	}
	m.Disk = &d
	return nil
}

// docker adds Docker's limit and use to m, when there is a reader.
func (s *Sampler) docker(ctx context.Context, m *Machine) error {
	if s.cfg.Docker == nil {
		return nil
	}
	d, err := s.cfg.Docker(ctx)
	if err != nil {
		return fmt.Errorf("read Docker's memory: %w", err)
	}
	m.Docker = &d
	return nil
}

// notePeaks tells StackPeak of each ticket stack larger than it was seen
// before. Each stack is told of, not only the largest yet: the smaller ones
// are what show that an unusual one was unusual.
func (s *Sampler) notePeaks(ctx context.Context, tickets []TicketUsage) {
	if s.cfg.StackPeak == nil {
		return
	}
	for _, t := range tickets {
		if s.grew(t.Project, t.Stack.MemoryBytes) {
			s.cfg.StackPeak(ctx, t.Project, t.Stack.MemoryBytes)
		}
	}
}

// grew keeps bytes as the stack's peak when it is its largest yet, and says
// whether it was.
func (s *Sampler) grew(stack string, bytes int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if bytes <= s.stackPeaks[stack] {
		return false
	}
	s.stackPeaks[stack] = bytes
	return true
}

// byTicket is a sample's tickets as they are found.
type byTicket map[string]*TicketUsage

func (b byTicket) get(key string) *TicketUsage {
	if b[key] == nil {
		b[key] = &TicketUsage{Ticket: key}
	}
	return b[key]
}

// list totals each ticket, heaviest first.
func (b byTicket) list() []TicketUsage {
	out := make([]TicketUsage, 0, len(b))
	for _, t := range b {
		t.Usage = t.Agents.plus(t.Stack)
		out = append(out, *t)
	}
	sortTickets(out)
	return out
}

// agents reads each live turn's process group from procs, adding it to its
// ticket's agents.
func (s *Sampler) agents(procs []Process, tickets byTicket) []AgentUsage {
	byGroup := map[int]Usage{}
	for _, p := range procs {
		byGroup[p.PGID] = byGroup[p.PGID].plus(p.Usage)
	}
	out := []AgentUsage{}
	for _, g := range s.cfg.Agents() {
		u, ok := byGroup[g.PGID]
		if !ok {
			continue // the turn ended between the two reads
		}
		out = append(out, AgentUsage{Agent: cmp.Or(g.Agent, g.Role), Role: g.Role, Ticket: g.Ticket, PGID: g.PGID, Usage: u})
		if g.Ticket != "" {
			t := tickets.get(g.Ticket)
			t.Agents = t.Agents.plus(u)
		}
	}
	return out
}

// stacks adds each ticket's Compose containers, naming its project on every
// ticket already seen.
func (s *Sampler) stacks(ctx context.Context, seen byTicket) error {
	if s.cfg.Stacks == nil || s.cfg.Projects == nil {
		return nil
	}
	projects, err := s.cfg.Projects(ctx)
	if err != nil {
		return fmt.Errorf("list ticket stacks: %w", err)
	}
	names := make([]string, 0, len(projects))
	for key, p := range projects {
		names = append(names, p)
		if t, ok := seen[key]; ok {
			t.Project = p
		}
	}
	use, err := s.cfg.Stacks.Stacks(ctx, names)
	if err != nil {
		return fmt.Errorf("read ticket stacks: %w", err)
	}
	for key, p := range projects {
		if u, ok := use[p]; ok {
			t := seen.get(key)
			t.Project, t.Stack = p, u
		}
	}
	return nil
}

// plan reads plan usage and its windows as they stand at now, or nil while
// nothing has reported: the CLI says nothing outside a turn, so zero with no
// window is no reading. A window that has since reset still counts, with no
// figure.
func (s *Sampler) plan(now time.Time) *PlanUsage {
	var current, weekly float64
	if s.cfg.Plan != nil {
		current, weekly = s.cfg.Plan()
	}
	var reported []ReportedWindow
	if s.cfg.Windows != nil {
		reported = s.cfg.Windows()
	}
	if current == 0 && weekly == 0 && len(reported) == 0 {
		return nil
	}
	return &PlanUsage{Current: current, Weekly: weekly, Windows: windowsAt(now, reported)}
}

func (s *Sampler) machine(ctx context.Context, procs []Process) Machine {
	s.mu.Lock()
	if s.memTotal == 0 {
		s.memTotal = s.cfg.MemoryTotal(ctx)
	}
	total := s.memTotal
	s.mu.Unlock()
	m := Machine{CPUs: s.cfg.CPUs, MemoryTotalBytes: total}
	for _, p := range procs {
		m.Usage = m.plus(p.Usage)
	}
	return m
}

func (s *Sampler) record(ctx context.Context, out Sample) error {
	body, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("encode sample: %w", err)
	}
	if err := s.cfg.Events.AppendSample(ctx, s.cfg.RunID, EventSampled, "run", string(body)); err != nil {
		return fmt.Errorf("record sample: %w", err)
	}
	s.mu.Lock()
	s.taken++
	s.mu.Unlock()
	return nil
}
