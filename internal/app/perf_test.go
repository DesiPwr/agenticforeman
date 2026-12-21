package app

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var perfStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func at(m int) time.Time { return perfStart.Add(time.Duration(m) * time.Minute) }

func pev(m int, kind, subject, body string) store.Event {
	return store.Event{RunID: 7, Kind: kind, Subject: subject, Body: body, CreatedAt: at(m)}
}

const gib = int64(1) << 30

// perfFixture is a run with two builders allowed and three tickets whose
// steps are known to the minute:
//
//   - DEV-1 builds 0-60, checks 60-70, QA 70-90, review 90-100, CI 100-120,
//     waits for approval 120-190, merges 190-195.
//   - DEV-2 is queued on the plan 0-30, builds 30-90, stalls 90-120 (no
//     report), builds 120-150, is held for a person 150-240, then builds
//     again to the run's end at 300.
//   - DEV-3 is queued on the plan 0-15 and for capacity 15-60, builds 60-100,
//     CI 100-110, fixes CI 110-130, CI 130-140, then waits for approval to
//     the run's end at 300.
func perfFixture() perfRun {
	r := store.Run{ID: 7, Epic: "ORBIT", StartedAt: perfStart}
	return perfRun{
		run: r, builders: 2, maxAgents: 6,
		tickets: []store.Ticket{
			{RunID: 7, Key: "DEV-1", State: scheduler.StateDone, PR: 11, PROpenedAt: at(100)},
			{RunID: 7, Key: "DEV-2", State: scheduler.StateBuilding},
			{RunID: 7, Key: "DEV-3", State: scheduler.StateReview, PR: 13, PROpenedAt: at(100)},
		},
		sessions: []store.Session{
			{ID: "b1", RunID: 7, TicketKey: "DEV-1", Role: hub.RoleBuilder, CreatedAt: at(0)},
			{ID: "q1", RunID: 7, TicketKey: "DEV-1", Role: hub.RoleQA, CreatedAt: at(70)},
			{ID: "r1", RunID: 7, TicketKey: "DEV-1", Role: hub.RoleReviewer, CreatedAt: at(90)},
			{ID: "b2", RunID: 7, TicketKey: "DEV-2", Role: hub.RoleBuilder, CreatedAt: at(30)},
			{ID: "b3", RunID: 7, TicketKey: "DEV-3", Role: hub.RoleBuilder, CreatedAt: at(60)},
		},
		events: []store.Event{
			pev(0, scheduler.EventTicketState, "DEV-2", scheduler.StateQueued),
			pev(0, scheduler.EventTicketState, "DEV-3", scheduler.StateQueued),
			pev(15, scheduler.EventCapacityWaiting, "DEV-3", `{"reason":"memory"}`),
			pev(60, "check_started", "DEV-1", `{"request":1}`),
			pev(70, "check_finished", "DEV-1", `{"request":1}`),
			pev(90, review.EventQAFindings, "DEV-1", `{"round":1}`),
			pev(90, scheduler.EventStalled, "DEV-2", `{"reason":"no report"}`),
			pev(110, scheduler.EventCIFixRound, "DEV-3", `{"round":1}`),
			pev(120, scheduler.EventCIPassed, "DEV-1", `{}`),
			pev(120, scheduler.EventStallRetry, "DEV-2", `{}`),
			pev(130, scheduler.EventCIPending, "DEV-3", `{}`),
			pev(140, scheduler.EventCIPassed, "DEV-3", `{}`),
			pev(150, scheduler.EventStallHeld, "DEV-2", `{"reason":"pick a vendor"}`),
			pev(190, github.EventApproved, "DEV-1", "approved"),
			pev(195, github.EventMerged, "DEV-1", "merged"),
			pev(240, EventResumeAsked, "DEV-2", `{"by":"n"}`),
			pev(300, api.EventRunEnded, "run", "finished"),
		},
		usage: []api.Usage{{Ticket: "DEV-1", CostUSD: 1.5}, {Ticket: "DEV-2", CostUSD: 2}, {Ticket: "DEV-3", CostUSD: 0.5}},
		samples: []resources.Sample{
			{At: at(10), Machine: resources.Machine{CPUs: 8, MemoryTotalBytes: 16 * gib, Docker: &resources.DockerMemory{TotalBytes: 8 * gib},
				Usage: resources.Usage{CPUPercent: 100, MemoryBytes: 4 * gib}},
				Agents:  []resources.AgentUsage{{Agent: "builder-DEV-1"}},
				Tickets: []resources.TicketUsage{{Ticket: "DEV-1", Stack: resources.Usage{MemoryBytes: gib}}}},
			{At: at(70), Machine: resources.Machine{CPUs: 8, MemoryTotalBytes: 16 * gib, Docker: &resources.DockerMemory{TotalBytes: 8 * gib},
				Usage: resources.Usage{CPUPercent: 300, MemoryBytes: 8 * gib}},
				Agents: []resources.AgentUsage{{Agent: "builder-DEV-2"}, {Agent: "builder-DEV-3"}, {Agent: "qa"}},
				Tickets: []resources.TicketUsage{{Ticket: "DEV-1", Stack: resources.Usage{MemoryBytes: 2 * gib}},
					{Ticket: "DEV-3", Stack: resources.Usage{MemoryBytes: gib / 2}}}},
			{At: at(120), Machine: resources.Machine{CPUs: 8, MemoryTotalBytes: 16 * gib, Docker: &resources.DockerMemory{TotalBytes: 8 * gib},
				Usage: resources.Usage{CPUPercent: 200, MemoryBytes: 6 * gib}},
				Agents: []resources.AgentUsage{{Agent: "builder-DEV-2"}, {Agent: "builder-DEV-3"}}},
		},
	}
}

func mins(n int) time.Duration { return time.Duration(n) * time.Minute }

func TestPerformanceTotalsFromKnownEvents(t *testing.T) {
	t.Parallel()
	p := buildPerformance([]perfRun{perfFixture()})
	if p.From == nil || !p.From.Equal(at(0)) || p.To == nil || !p.To.Equal(at(195)) || p.WallClock != mins(195) {
		t.Errorf("From %v, To %v, WallClock %s; want first build, last merge, 3h15m", p.From, p.To, p.WallClock)
	}
	if p.Working != mins(155) || p.WaitingOnPeople != mins(40) || p.Neither != 0 {
		t.Errorf("working %s, waiting on people %s, neither %s; want 2h35m, 40m, 0", p.Working, p.WaitingOnPeople, p.Neither)
	}
	if p.TicketWorking != mins(355) || p.TicketWaiting != mins(320) || p.TicketStalled != mins(30) {
		t.Errorf("summed working %s, waiting %s, stalled %s; want 5h55m, 5h20m, 30m", p.TicketWorking, p.TicketWaiting, p.TicketStalled)
	}
	if p.Finished != 1 || math.Abs(p.TicketsPerDay-1440.0/155) > 0.001 {
		t.Errorf("finished %d, per day %.3f; want 1, %.3f", p.Finished, p.TicketsPerDay, 1440.0/155)
	}
}

func TestPerformanceTicketsSortedByTotalWithSlowestStep(t *testing.T) {
	t.Parallel()
	p := buildPerformance([]perfRun{perfFixture()})
	type row struct {
		key     string
		total   time.Duration
		slowest string
		rounds  int
		cost    float64
	}
	var got []row
	for _, tp := range p.Tickets {
		got = append(got, row{tp.Ticket, tp.Total, tp.Slowest, tp.CIRounds, tp.CostUSD})
	}
	want := []row{
		{"DEV-2", mins(270), api.StepBuild, 0, 2},
		{"DEV-3", mins(240), api.StepApproval, 1, 0.5},
		{"DEV-1", mins(195), api.StepApproval, 0, 1.5},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tickets\n got %+v\nwant %+v", got, want)
	}
	one := p.Tickets[2].Steps
	wantSteps := map[string]time.Duration{api.StepBuild: mins(60), api.StepChecks: mins(10), api.StepQA: mins(20),
		api.StepReview: mins(10), api.StepCI: mins(20), api.StepApproval: mins(70), api.StepMerge: mins(5)}
	for step, d := range wantSteps {
		if one[step] != d {
			t.Errorf("DEV-1 %s = %s, want %s", step, one[step], d)
		}
	}
	two := p.Tickets[0].Steps
	if two[api.StepBuild] != mins(150) || two[api.StepStalled] != mins(30) || two[api.StepHeld] != mins(90) {
		t.Errorf("DEV-2 steps = %v; want build 2h30m, stalled 30m, held 1h30m", two)
	}
}

// Builders sit idle 0-15 because the plan holds both queued tickets, 15-30
// because DEV-3 waits for capacity, and otherwise only when nothing is left
// to start.
func TestPerformanceIdleSplitAndPeaks(t *testing.T) {
	t.Parallel()
	p := buildPerformance([]perfRun{perfFixture()})
	c := p.Concurrency
	if c.Builders != 2 || c.MaxAgents != 6 || c.PeakAgents != 3 || c.AvgAgents != 2 {
		t.Errorf("concurrency = %+v; want 2 builders, 6 agents, peak 3, average 2", c)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(c.IdlePlan, 15.0/390) || !near(c.IdleCapacity, 15.0/390) || !near(c.IdleNoWork, 140.0/390) {
		t.Errorf("idle plan %.4f, capacity %.4f, no work %.4f; want %.4f, %.4f, %.4f",
			c.IdlePlan, c.IdleCapacity, c.IdleNoWork, 15.0/390, 15.0/390, 140.0/390)
	}
	r := p.Resources
	if r.CPUs != 8 || r.MemoryBytes != 16*gib || r.DockerBytes != 8*gib {
		t.Errorf("machine = %+v", r)
	}
	if r.PeakCPU != 300 || r.AvgCPU != 200 || r.PeakMemory != 8*gib || r.AvgMemory != 6*gib {
		t.Errorf("machine use = %+v; want CPU 300 peak 200 average, memory 8 GiB peak 6 GiB average", r)
	}
	wantStacks := []api.StackPeak{{Ticket: "DEV-1", PeakMemory: 2 * gib}, {Ticket: "DEV-3", PeakMemory: gib / 2}}
	if !slices.Equal(r.Stacks, wantStacks) {
		t.Errorf("stacks = %+v, want %+v", r.Stacks, wantStacks)
	}
	wantStalls := []api.StallLoss{{Ticket: "DEV-2", Reason: "no report", Lost: mins(30)}}
	if !slices.Equal(p.Stalls, wantStalls) {
		t.Errorf("stalls = %+v, want %+v", p.Stalls, wantStalls)
	}
}

func TestPerformancePageSaysEachPart(t *testing.T) {
	t.Parallel()
	p := buildPerformance([]perfRun{perfFixture()})
	for _, pg := range []struct {
		name string
		p    page
		head string
	}{{"text", textPage{}, "\nPerformance\n"}, {"markdown", markdownPage{}, "\n## Performance\n"}} {
		out := performancePage(p, pg.p)
		for _, want := range []string{pg.head, "3h15m", "2h35m", "40m", "Tickets finished: 1", "9.3 per day",
			"DEV-2", "build", "idle", "plan", "capacity", "8 CPUs", "Lost to stalls", "no report"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s page has no %q:\n%s", pg.name, want, out)
			}
		}
	}
}

// A run with no events and no samples still has a section, saying so.
func TestPerformanceOfAnEmptyRun(t *testing.T) {
	t.Parallel()
	p := buildPerformance([]perfRun{{run: store.Run{ID: 1}}})
	if p.From != nil || p.WallClock != 0 || len(p.Tickets) != 0 || p.Stalls == nil {
		t.Errorf("empty run = %+v", p)
	}
	if out := performancePage(p, textPage{}); !strings.Contains(out, "No ticket has started building.") {
		t.Errorf("page:\n%s", out)
	}
}

// The backend's report and the epic's performance read the store alone.
func TestBackendReportAndEpicHavePerformance(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rep.Text, "\nPerformance\n") || !strings.Contains(rep.Markdown, "## Performance") {
		t.Errorf("report has no Performance section:\n%s", rep.Text)
	}
	ep, err := f.b.EpicPerformance(ctx, f.run.Epic)
	if err != nil {
		t.Fatal(err)
	}
	if len(ep.Runs) != 1 || ep.Runs[0] != f.run.ID || !strings.Contains(ep.Markdown, "## Performance") {
		t.Errorf("epic performance = %+v", ep)
	}
	if _, err := f.b.EpicPerformance(ctx, "NOPE"); err == nil {
		t.Error("an epic with no runs gave no error")
	}
}
