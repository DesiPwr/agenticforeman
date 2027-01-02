package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runName names a run's sandboxes, and so its tickets' Compose projects.
func runName(runID int64) string { return fmt.Sprintf("afm%d", runID) }

// sandboxProject is the Compose project of a ticket's stack in a run, the
// ticket being in the run's own repo.
func sandboxProject(runID int64, key string) string {
	return sandbox.ProjectName(runName(runID), key)
}

// laneProject is the Compose project of a ticket's stack in a run whose own
// repo is runRepo, the ticket being in repo; empty is the run's own.
func laneProject(runID int64, runRepo, repo, key string) string {
	return sandbox.ProjectName(laneRunName(runID, runRepo, repo), key)
}

// samplerDeps is what a run's sampler reads: the runner's live turns, plan
// usage and its windows, and whether the run's tickets have stacks, and of
// which GitHub repo, whose stack peaks it keeps. Nil readers are the real
// ps and docker.
type samplerDeps struct {
	Live    func() []claudecli.LiveTurn
	Plan    func() (current, weekly float64)
	Windows func() []claudecli.UsageWindow
	Stack   bool
	Repo    string
	Procs   resources.ProcessReader
	Stacks  resources.StackReader
	Docker  func(ctx context.Context) (resources.DockerMemory, error)
	Disk    func(ctx context.Context) (disk.Space, error) // nil reads no disk
	Log     *slog.Logger
}

// storeSink records samples on the run's event stream.
type storeSink struct{ st *store.Store }

func (s storeSink) AppendSample(ctx context.Context, runID int64, kind, subject, body string) error {
	_, err := s.st.AppendEvent(ctx, store.Event{RunID: runID, Kind: kind, Subject: subject, Body: body})
	return err //nolint:wrapcheck // store errors say what failed
}

// runSampler builds the sampler of one run. Its tickets' stacks are read
// only when the run has a stack.
func runSampler(st *store.Store, runID int64, d samplerDeps) (*resources.Sampler, error) {
	cfg := resources.Config{RunID: runID, Procs: d.Procs, Events: storeSink{st: st}, Plan: d.Plan, Disk: d.Disk, Log: d.Log}
	if cfg.Procs == nil {
		cfg.Procs = resources.PS{}
	}
	if d.Live != nil {
		cfg.Agents = func() []resources.Group {
			var gs []resources.Group
			for _, t := range d.Live() {
				gs = append(gs, resources.Group{Agent: t.Agent.Name, Role: t.Agent.Role, Ticket: t.Agent.Ticket, PGID: t.PGID})
			}
			return gs
		}
	}
	if d.Windows != nil {
		cfg.Windows = reportedWindows(d.Windows)
	}
	if d.Stack {
		sampleStacks(&cfg, st, runID, d)
	}
	return resources.NewSampler(cfg) //nolint:wrapcheck // configuration errors read on their own
}

// sampleStacks has cfg read the run's tickets' stacks and Docker's memory,
// and keep each stack's peak for the run's repo.
func sampleStacks(cfg *resources.Config, st *store.Store, runID int64, d samplerDeps) {
	cfg.Stacks = d.Stacks
	if cfg.Stacks == nil {
		cfg.Stacks = resources.Docker{}
	}
	cfg.Docker = d.Docker
	if cfg.Docker == nil {
		cfg.Docker = resources.Docker{}.Memory
	}
	log := cmp.Or(d.Log, slog.New(slog.DiscardHandler))
	cfg.StackPeak = func(ctx context.Context, stack string, n int64) {
		recordPeak(ctx, st, d.Repo, stack, n, log.Warn)
	}
	cfg.Projects = func(ctx context.Context) (map[string]string, error) {
		r, err := st.GetRun(ctx, runID)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		tickets, err := st.ListTickets(ctx, runID)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		out := make(map[string]string, len(tickets))
		for _, t := range tickets {
			out[t.Key] = laneProject(runID, r.Repo, t.Repo, t.Key)
		}
		return out, nil
	}
}

// reportedWindows reads the runner's plan usage windows for the sampler.
func reportedWindows(plan func() []claudecli.UsageWindow) func() []resources.ReportedWindow {
	return func() []resources.ReportedWindow {
		var ws []resources.ReportedWindow
		for _, w := range plan() {
			ws = append(ws, resources.ReportedWindow{Name: w.Name, Used: w.Used, ResetsAt: w.ResetsAt})
		}
		return ws
	}
}

// whileSampling runs build with s sampling alongside it, and returns once
// both have stopped, so no sample is written after the run's store closes.
func whileSampling(ctx context.Context, s *resources.Sampler, build func(context.Context) error) error {
	return alongside(ctx, s.Run, build)
}

// alongside runs build with bg running beside it, and returns once both
// have stopped.
func alongside(ctx context.Context, bg func(context.Context), build func(context.Context) error) error {
	sctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		bg(sctx)
	}()
	defer func() {
		stop()
		<-done
	}()
	return build(ctx)
}

// samples reads every resource sample of a run, oldest first.
func (b *backend) samples(ctx context.Context, runID int64) ([]resources.Sample, error) {
	evs, err := b.st.ListSubjectEvents(ctx, runID, "run", resources.EventSampled)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]resources.Sample, len(evs))
	for i, e := range evs {
		if err := json.Unmarshal([]byte(e.Body), &out[i]); err != nil {
			return nil, fmt.Errorf("read resource sample %d: %w", e.ID, err)
		}
	}
	return out, nil
}

// Resources returns a run's latest resource sample, with plan usage as the
// server read it itself, so it is never what a past run last saw. A run
// with no sample yet, or a server with no run, answers with plan usage alone.
func (b *backend) Resources(ctx context.Context, ref api.RunRef) (api.Sample, error) {
	s, err := b.resourceSample(ctx, ref)
	if err == nil {
		u := b.cfg.GitHub.Meter().Usage()
		s.GitHub = &u
	}
	return s, err
}

// resourceSample is Resources without the server's GitHub calls.
func (b *backend) resourceSample(ctx context.Context, ref api.RunRef) (api.Sample, error) {
	reading, now := b.planUsage.Reading(), time.Now()
	r, err := b.run(ctx, ref)
	if ref == api.Latest && errors.Is(err, api.ErrNotFound) {
		return api.Sample{Plan: withReading(nil, reading, now)}, nil
	}
	if err != nil {
		return api.Sample{}, err
	}
	ss, err := b.samples(ctx, r.ID)
	if err != nil {
		return api.Sample{}, err
	}
	if len(ss) == 0 {
		return api.Sample{RunID: r.ID, Plan: withReading(nil, reading, now)}, nil
	}
	s, err := b.withStacks(ctx, ss[len(ss)-1])
	if err != nil {
		return api.Sample{}, err
	}
	if r.State != store.RunRunning {
		runs := b.cfg.GroupRuns
		if runs == nil {
			runs = groupRuns
		}
		s = liveAgents(s, runs)
	}
	s.Plan = withReading(s.Plan, reading, now)
	return s, nil
}

// liveAgents is a sample of a run that is not running as far as its agents
// still run: it was taken before the run ended, so only an agent whose
// process group runs now is kept, and each ticket loses the use of the
// agents it lost.
func liveAgents(s api.Sample, runs func(pgid int) bool) api.Sample {
	var kept []resources.AgentUsage
	byTicket := map[string]resources.Usage{}
	for _, a := range s.Agents {
		if !runs(a.PGID) {
			continue
		}
		kept = append(kept, a)
		u := byTicket[a.Ticket]
		byTicket[a.Ticket] = resources.Usage{CPUPercent: u.CPUPercent + a.CPUPercent, MemoryBytes: u.MemoryBytes + a.MemoryBytes}
	}
	tickets := slices.Clone(s.Tickets)
	for i, tu := range tickets {
		tu.Agents = byTicket[tu.Ticket]
		tu.Usage = resources.Usage{CPUPercent: tu.Agents.CPUPercent + tu.Stack.CPUPercent, MemoryBytes: tu.Agents.MemoryBytes + tu.Stack.MemoryBytes}
		tickets[i] = tu
	}
	s.Agents, s.Tickets = kept, tickets
	return s
}

// groupRuns reports whether process group pgid has a process running; one
// afm may not signal still runs.
func groupRuns(pgid int) bool {
	return pgid > 0 && !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

// RunResources returns each ticket's peaks and averages over a run.
func (b *backend) RunResources(ctx context.Context, ref api.RunRef) (api.RunResources, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.RunResources{}, err
	}
	ss, err := b.samples(ctx, r.ID)
	if err != nil {
		return api.RunResources{}, err
	}
	return resources.Summarise(r.ID, ss), nil
}

// writeResources lays each ticket's peaks out as a table for the report.
func writeResources(w io.Writer, rr api.RunResources) {
	if rr.Samples == 0 {
		_, _ = fmt.Fprintln(w, "\nNo resource samples recorded.")
		return
	}
	_, _ = fmt.Fprintf(w, "\nResources (%d samples)\n", rr.Samples)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TICKET\tPEAK_MEMORY\tAVG_MEMORY\tPEAK_CPU\tAVG_CPU\tSAMPLES")
	for _, t := range rr.Tickets {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%.0f%%\t%.0f%%\t%d\n", t.Ticket, resources.FormatBytes(t.PeakMemory),
			resources.FormatBytes(t.AvgMemory), t.PeakCPU, t.AvgCPU, t.Samples)
	}
	_ = tw.Flush()
}
