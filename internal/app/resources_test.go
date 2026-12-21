package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func appendSample(t *testing.T, st *store.Store, s resources.Sample) {
	t.Helper()
	body, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(context.Background(), store.Event{RunID: s.RunID, Kind: resources.EventSampled, Subject: "run", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

func ticketAt(key string, cpu float64, mem int64) resources.TicketUsage {
	return resources.TicketUsage{Ticket: key, Usage: resources.Usage{CPUPercent: cpu, MemoryBytes: mem}}
}

// resourcesNow asks b for a run's resources, waits for the plan read that
// starts, and asks again.
func resourcesNow(t *testing.T, b *backend, ref api.RunRef) api.Sample {
	t.Helper()
	if _, err := b.Resources(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	b.planUsage.wait()
	got, err := b.Resources(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestBackendResourcesWithNoSampleIsThePlanAlone(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	got, err := f.b.Resources(context.Background(), api.Latest)
	if err != nil || got.RunID != f.run.ID || !got.At.IsZero() || got.Plan == nil || !got.Plan.Reading {
		t.Errorf("Resources = %+v, %v; want the run's plan usage, being read", got, err)
	}
	f.b.planUsage.wait()
	got = resourcesNow(t, f.b, api.Latest)
	if got.Plan == nil || got.Plan.Reading || got.Plan.Weekly != 0.38 || got.Plan.At.IsZero() || got.Plan.Windows == nil {
		t.Errorf("Plan = %+v, want the server's 38%% with the time it was read", got.Plan)
	}
	peaks, err := f.b.RunResources(context.Background(), api.Latest)
	if err != nil || peaks.Samples != 0 || peaks.Tickets == nil || peaks.RunID != f.run.ID {
		t.Errorf("RunResources = %+v, %v; want zero samples and an empty list", peaks, err)
	}
	if _, err := f.b.Resources(context.Background(), 999); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown run: err = %v, want not found", err)
	}
}

// A server could show 77% from its last run's sample, taken before a
// week reset, while /usage said 38%.
func TestBackendResourcesShowTheServersOwnPlanReading(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	resets := time.Now().Add(-72 * time.Hour)
	used := 0.77
	appendSample(t, f.st, resources.Sample{RunID: f.run.ID, At: resets.Add(-24 * time.Hour), Plan: &resources.PlanUsage{
		Current: 0.77, Weekly: 0.77,
		Windows: []resources.PlanWindow{{Name: "seven_day", Model: resources.ModelAll, Used: &used, ResetsAt: resets}},
	}})
	got := resourcesNow(t, f.b, api.Latest).Plan
	if got == nil || got.Weekly != 0.38 || got.Current != 0.38 || got.Reading || got.At.IsZero() {
		t.Fatalf("Plan = %+v, want the server's own 38%%, not the old sample's 77%%", got)
	}
	if len(got.Windows) != 1 || got.Windows[0].Used != nil {
		t.Errorf("Windows = %+v, want the reset week with no figure", got.Windows)
	}
}

func TestBackendResourcesWithNoRunIsThePlanAlone(t *testing.T) {
	t.Parallel()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	usage := &fakeUsage{answers: []usageAnswer{{weekly: 0.32, resets: time.Now().Add(time.Hour)}}}
	b := newBackend(st, backendConfig{PlanUsage: usage.read(time.Now)})
	t.Cleanup(b.Close)
	got := resourcesNow(t, b, api.Latest)
	if got.RunID != 0 || got.Plan == nil || got.Plan.Weekly != 0.32 || usage.count() != 1 {
		t.Errorf("Resources with no run = %+v, reads %d; want the plan alone, read once", got, usage.count())
	}
	if _, err := b.Resources(context.Background(), 7); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("a named run that does not exist: err = %v, want not found", err)
	}
}

func TestBackendResourcesAreTheLatestSampleAndPeaksOverTheRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	first := resources.Sample{RunID: f.run.ID, At: time.Unix(100, 0).UTC(), Tickets: []resources.TicketUsage{
		ticketAt("DEV-28", 50, 900<<20), ticketAt("DEV-29", 10, 100<<20),
	}}
	latest := resources.Sample{RunID: f.run.ID, At: time.Unix(130, 0).UTC(), Tickets: []resources.TicketUsage{
		ticketAt("DEV-29", 30, 300<<20), ticketAt("DEV-28", 150, 100<<20),
	}}
	appendSample(t, f.st, first)
	// Another event between samples is skipped.
	if err := f.b.event(ctx, f.run.ID, "ticket_state", "DEV-28", "review"); err != nil {
		t.Fatal(err)
	}
	appendSample(t, f.st, latest)
	got, err := f.b.Resources(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if !got.At.Equal(latest.At) || len(got.Tickets) != 2 || got.Tickets[0].Ticket != "DEV-29" {
		t.Errorf("Resources = %+v, want the latest sample", got)
	}
	peaks, err := f.b.RunResources(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	want := []resources.TicketPeak{
		{Ticket: "DEV-28", Samples: 2, PeakCPU: 150, AvgCPU: 100, PeakMemory: 900 << 20, AvgMemory: 500 << 20},
		{Ticket: "DEV-29", Samples: 2, PeakCPU: 30, AvgCPU: 20, PeakMemory: 300 << 20, AvgMemory: 200 << 20},
	}
	if peaks.Samples != 2 || len(peaks.Tickets) != 2 || peaks.Tickets[0] != want[0] || peaks.Tickets[1] != want[1] {
		t.Errorf("RunResources = %+v\nwant tickets %+v", peaks, want)
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Resources) != 2 || rep.Resources[0] != want[0] {
		t.Errorf("report resources = %+v, want %+v", rep.Resources, want)
	}
	for _, line := range []string{"Resources (2 samples)", "DEV-28  900.0 MiB", "150%"} {
		if !strings.Contains(rep.Text, line) {
			t.Errorf("report lacks %q:\n%s", line, rep.Text)
		}
	}
}

func agentNames(s api.Sample) []string {
	var out []string
	for _, a := range s.Agents {
		out = append(out, a.Agent)
	}
	return out
}

// A stopped or finished run's last sample was taken while its agents ran;
// Resources lists only those whose process group still runs, and
// takes the others out of their ticket's use.
func TestBackendResourcesOfAnEndedRunListOnlyAgentsStillRunning(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	agents := []resources.AgentUsage{
		{Agent: "architect", Role: "architect", PGID: 41, Usage: resources.Usage{MemoryBytes: 348 << 20}},
		{Agent: "builder-DEV-28", Role: "builder", Ticket: "DEV-28", PGID: 42, Usage: resources.Usage{MemoryBytes: 200 << 20}},
		{Agent: "builder-DEV-29", Role: "builder", Ticket: "DEV-29", PGID: 43, Usage: resources.Usage{MemoryBytes: 100 << 20}},
	}
	dev28 := resources.TicketUsage{Ticket: "DEV-28", Agents: resources.Usage{MemoryBytes: 200 << 20},
		Stack: resources.Usage{MemoryBytes: 50 << 20}, Usage: resources.Usage{MemoryBytes: 250 << 20}}
	dev29 := resources.TicketUsage{Ticket: "DEV-29", Agents: resources.Usage{MemoryBytes: 100 << 20}, Usage: resources.Usage{MemoryBytes: 100 << 20}}
	appendSample(t, f.st, resources.Sample{RunID: f.run.ID, At: time.Unix(100, 0).UTC(), Agents: agents, Tickets: []resources.TicketUsage{dev28, dev29}})
	f.b.cfg.GroupRuns = func(pgid int) bool { return pgid == 43 }

	got, err := f.b.Resources(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agents) != 3 {
		t.Errorf("running run's agents = %v, want all three as sampled", agentNames(got))
	}

	if err := f.st.SetRunState(ctx, f.run.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	got, err = f.b.Resources(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if n := agentNames(got); len(n) != 1 || n[0] != "builder-DEV-29" {
		t.Errorf("stopped run's agents = %v, want only builder-DEV-29, whose process runs", n)
	}
	want := map[string]int64{"DEV-28": 50 << 20, "DEV-29": 100 << 20} // DEV-28's stack alone, DEV-29's running builder
	for _, tk := range got.Tickets {
		if tk.MemoryBytes != want[tk.Ticket] {
			t.Errorf("%s = %+v, want %d bytes in use", tk.Ticket, tk, want[tk.Ticket])
		}
	}
}

func TestBackendReportWithNoSamplesSaysSo(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	rep, err := f.b.Report(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Resources == nil || !strings.Contains(rep.Text, "No resource samples recorded.") {
		t.Errorf("resources %v, text:\n%s", rep.Resources, rep.Text)
	}
}

func TestBackendResourcesRefusesACorruptSample(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: resources.EventSampled, Subject: "run", Body: "{"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.Resources(context.Background(), api.Latest); err == nil {
		t.Error("a corrupt sample was read without an error")
	}
	if _, err := f.b.RunResources(context.Background(), api.Latest); err == nil {
		t.Error("a corrupt sample was summed without an error")
	}
}

type fixedProcs []resources.Process

func (p fixedProcs) Processes(context.Context) ([]resources.Process, error) { return p, nil }

type fixedStacks map[string]resources.Usage

func (s fixedStacks) Stacks(_ context.Context, projects []string) (map[string]resources.Usage, error) {
	out := map[string]resources.Usage{}
	for _, p := range projects {
		if u, ok := s[p]; ok {
			out[p] = u
		}
	}
	return out, nil
}

// A run's sampler reads the runner's live turns and the run's tickets'
// stacks, and records into the store the API reads.
func TestRunSamplerRecordsWhatTheAPIReads(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	resets := time.Now().Add(time.Hour).Truncate(time.Second)
	live := func() []claudecli.LiveTurn {
		return []claudecli.LiveTurn{{Agent: runtime.BuilderFor("DEV-29"), PGID: 50}, {Agent: runtime.Agent{Role: "reviewer", Ticket: "DEV-28"}, PGID: 60}}
	}
	s, err := runSampler(f.st, f.run.ID, samplerDeps{
		Live: live, Stack: true, Procs: fixedProcs{{PGID: 50, Usage: resources.Usage{MemoryBytes: 10 << 20}}, {PGID: 60, Usage: resources.Usage{MemoryBytes: 5 << 20}}},
		Stacks: fixedStacks{sandboxProject(f.run.ID, "DEV-28"): {MemoryBytes: 1 << 30}},
		Docker: dockerOf(8 << 30),
		Plan:   func() (float64, float64) { return 0.25, 0.5 },
		Windows: func() []claudecli.UsageWindow {
			return []claudecli.UsageWindow{{Name: "seven_day_fable", Used: 0.4, ResetsAt: resets}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.Resources(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tickets) != 2 || got.Tickets[0].Ticket != "DEV-28" || got.Tickets[0].Stack.MemoryBytes != 1<<30 ||
		got.Tickets[0].Agents.MemoryBytes != 5<<20 || got.Tickets[1].Ticket != "DEV-29" {
		t.Errorf("tickets = %+v, want DEV-28 (stack and reviewer) then DEV-29", got.Tickets)
	}
	if len(got.Agents) != 2 || got.Agents[0].Agent != runtime.BuilderFor("DEV-29").Name || got.Agents[1].Agent != "reviewer" {
		t.Errorf("agents = %+v", got.Agents)
	}
	// The sample records the runner's figures; the API shows the server's
	// own weekly reading with the windows the runner reported.
	ss, err := f.b.samples(ctx, f.run.ID)
	if err != nil || len(ss) != 1 || ss[0].Plan == nil || ss[0].Plan.Current != 0.25 || ss[0].Plan.Weekly != 0.5 {
		t.Fatalf("recorded samples = %+v, %v; want the runner's plan usage", ss, err)
	}
	if got.Plan == nil {
		t.Fatal("no plan usage")
	}
	if w := got.Plan.Windows; len(w) != 1 || w[0].Model != "Fable" || w[0].Used == nil || *w[0].Used != 0.4 || !w[0].ResetsAt.Equal(resets) {
		t.Errorf("plan windows = %+v, want the runner's Fable window", w)
	}
}

// A run samples from the moment it starts building, and stops sampling
// before the build's end returns, so nothing writes after the store closes.
func TestWhileSamplingSamplesUntilTheBuildEnds(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s, err := runSampler(f.st, f.run.ID, samplerDeps{Procs: fixedProcs{{PGID: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	buildErr := errors.New("build stopped")
	err = whileSampling(ctx, s, func(ctx context.Context) error {
		// The first sample is taken at once; wait for it.
		if !eventually(func() bool { _, err := f.b.Resources(ctx, api.Latest); return err == nil }) {
			t.Error("no sample while the build ran")
		}
		return buildErr
	})
	if !errors.Is(err, buildErr) {
		t.Errorf("err = %v, want the build's", err)
	}
}

// The build's end returns only once the work beside it has stopped, so the
// sampler never writes after the store closes.
func TestAlongsideReturnsOnceTheWorkBesideItStops(t *testing.T) {
	t.Parallel()
	var stopped atomic.Bool
	bg := func(ctx context.Context) {
		<-ctx.Done()
		stopped.Store(true)
	}
	buildErr := errors.New("build stopped")
	if err := alongside(t.Context(), bg, func(context.Context) error { return buildErr }); !errors.Is(err, buildErr) {
		t.Errorf("err = %v, want the build's", err)
	}
	if !stopped.Load() {
		t.Error("alongside returned while the work beside it ran on")
	}
}

func TestRunSamplerWithNoStackReadsNoStacks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s, err := runSampler(f.st, f.run.ID, samplerDeps{Procs: fixedProcs{}, Stacks: fixedStacks{"x": {}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Sample(context.Background())
	if err != nil || len(got.Tickets) != 0 {
		t.Errorf("sample %+v, %v", got, err)
	}
}
