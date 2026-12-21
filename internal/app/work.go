package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// workRecent is how long an ended run stays on the Work board, so where
// its tickets' time went can still be read.
const workRecent = 3 * 24 * time.Hour

// Work is this server's part of the Work screen (docs/contracts/work.md):
// its runs going or ended lately, each ticket's stage, wait and where its
// time went, the gauges, the agents running now, the activity and the
// epics' cards. It reads the store alone, never GitHub or the tracker
// beyond what Home reads.
func (b *backend) Work(ctx context.Context) (api.Work, error) {
	runs, err := b.workRuns(ctx, time.Now())
	if err != nil {
		return api.Work{}, err
	}
	out := api.Work{}
	g := b.usageGauge()
	var latest api.Sample
	for _, r := range runs {
		wr, err := b.workRun(ctx, r)
		if err != nil {
			return api.Work{}, err
		}
		out.Runs = append(out.Runs, wr.run)
		out.Tickets = append(out.Tickets, wr.tickets...)
		out.Activity = append(out.Activity, wr.activity...)
		if r.State != store.RunRunning {
			continue
		}
		out.Agents = append(out.Agents, wr.agents...)
		g = addRunGauges(g, r, wr)
		if wr.sample != nil && (latest.At.IsZero() || wr.sample.At.After(latest.At)) {
			latest = *wr.sample
		}
	}
	pins, err := b.pinsByTicket(ctx)
	if err != nil {
		return api.Work{}, err
	}
	for i := range out.Tickets {
		out.Tickets[i].Pin = pins[out.Tickets[i].Key].Machine
	}
	g = machineGauges(g, latest, out.Tickets)
	out.Servers = []api.WorkServer{{Gauges: g}}
	out.Epics = b.workEpics(ctx, out.Tickets)
	return out, nil
}

// workRuns are the runs on the board, newest first: those planned,
// running or stopped, and those that finished within workRecent of now.
func (b *backend) workRuns(ctx context.Context, now time.Time) ([]store.Run, error) {
	var out []store.Run
	for _, state := range []string{store.RunPlanned, store.RunRunning, store.RunStopped, store.RunFinished} {
		rs, err := b.st.ListRuns(ctx, state)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		for _, r := range rs {
			if r.State == store.RunFinished && now.Sub(r.StartedAt) > workRecent {
				continue
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(x, y store.Run) int { return cmp.Compare(y.ID, x.ID) })
	return out, nil
}

// workRunPart is one run's part of the board.
type workRunPart struct {
	run      api.WorkRun
	tickets  []api.WorkTicket
	agents   []api.WorkAgent
	activity []api.WorkEvent
	builders int
	sample   *api.Sample
}

func (b *backend) workRun(ctx context.Context, r store.Run) (workRunPart, error) {
	pr, err := b.perfRun(ctx, r)
	if err != nil {
		return workRunPart{}, err
	}
	plan, err := b.planTimes(ctx, r)
	if err != nil {
		return workRunPart{}, err
	}
	waits, err := b.st.PRWaits(ctx, r.ID)
	if err != nil {
		return workRunPart{}, err //nolint:wrapcheck // store errors say what failed
	}
	approved, _, err := b.runPlan(ctx, r.ID)
	if err != nil {
		return workRunPart{}, err
	}
	perf := buildPerformance([]perfRun{pr})
	first := scheduler.FirstMarks(pr.events)
	part := workRunPart{builders: pr.builders,
		run: api.WorkRun{ID: r.ID, Epic: r.Epic, State: r.State, StartedAt: r.StartedAt, Tickets: len(pr.tickets)}}
	for _, t := range pr.tickets {
		if why, ok := approved.Held(t.Key); ok && t.Waits == "" {
			t.Waits = "waiting for a person: " + why
		}
		wt := workTicketOf(r, t, waits[t.Key], plan)
		wt.Steps = append(wt.Steps, perfSteps(perf.Tickets, t.Key)...)
		wt.Total = sumSeconds(wt.Steps)
		wt.Slowest = api.SlowestStep(wt.Steps)
		wt.Machine, wt.PlacedWhy = placedOf(pr.events, t.Key)
		wt.First = first[t.Key]
		part.tickets = append(part.tickets, wt)
		part.run.Merged += oneIf(t.State == scheduler.StateDone)
		part.run.Building += oneIf(t.State == scheduler.StateBuilding)
	}
	for _, s := range feed(r, pr.tickets, pr.events) {
		part.activity = append(part.activity, api.WorkEvent{Run: s.Run, Ticket: s.Ticket, Agent: s.Agent, Text: s.Text, At: s.At})
	}
	if r.State != store.RunPlanned {
		// The run's start is its first line, as its tickets' timelines begin.
		part.activity = append(part.activity, api.WorkEvent{Run: r.ID, Agent: "afm", Text: fmt.Sprintf("Run %d started", r.ID), At: r.StartedAt})
	}
	if len(pr.samples) > 0 {
		s := pr.samples[len(pr.samples)-1]
		part.sample = &s
		part.agents = workAgents(r.ID, s, part.activity)
	}
	return part, nil
}

// planTimes is when a run's plan was made and approved: approved is zero
// while it waits, and both are zero for a run with no plan.
type planTimes struct{ made, approved time.Time }

func (b *backend) planTimes(ctx context.Context, r store.Run) (planTimes, error) {
	p, err := b.st.GetPlan(ctx, r.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return planTimes{}, nil
	case err != nil:
		return planTimes{}, err //nolint:wrapcheck // store errors say what failed
	}
	return planTimes{made: cmp.Or(r.StartedAt, p.CreatedAt), approved: p.ApprovedAt}, nil
}

func oneIf(b bool) int {
	if b {
		return 1
	}
	return 0
}

// workTicketOf is a ticket's card without its performance steps: its
// stage, what it waits on and why, and its plan step.
func workTicketOf(r store.Run, t store.Ticket, w store.PRWait, p planTimes) api.WorkTicket {
	wt := api.WorkTicket{Run: r.ID, Epic: r.Epic, Key: t.Key, Repo: t.Repo, Stage: t.State, PR: t.PR}
	if !t.StartedAt.IsZero() {
		wt.StartedAt = &t.StartedAt
	}
	wt.Waits, wt.Why = waitOf(r, t, w, p)
	if r.State == store.RunPlanned {
		wt.Stage = "planned"
	}
	wt.Steps = []api.WorkStep{{Step: api.StepPlan, Seconds: planSeconds(p)}}
	return wt
}

func planSeconds(p planTimes) int64 {
	if p.made.IsZero() {
		return 0
	}
	end := p.approved
	if end.IsZero() {
		end = time.Now()
	}
	return int64(max(end.Sub(p.made), 0).Seconds())
}

// waitOf is what a ticket waits on and why, in the board's kinds.
func waitOf(r store.Run, t store.Ticket, w store.PRWait, p planTimes) (string, string) {
	switch {
	case r.State == store.RunPlanned && p.approved.IsZero():
		return api.WaitYou, "its plan waits for your approval"
	case t.State == scheduler.StateQueued && scheduler.PlanHolds(t.Waits):
		return api.WaitPlan, t.Waits
	case t.State == scheduler.StateQueued && strings.HasPrefix(t.Waits, scheduler.WaitPlanUsage):
		return api.WaitUsage, t.Waits
	case t.State == scheduler.StateQueued && len(scheduler.WaitsOn(t.Waits)) > 0:
		return api.WaitTicket, t.Waits
	case t.State == scheduler.StateQueued:
		return api.WaitBuilder, cmp.Or(t.Waits, "waits for a free builder")
	case t.State == scheduler.StateBuilding && t.Waits != "":
		return api.WaitTicket, t.Waits
	case t.State == scheduler.StateHeld || t.State == scheduler.StateStalled || t.State == scheduler.StateInterrupted:
		return api.WaitYou, cmp.Or(t.Waits, "afm holds it for you: resume or drop it")
	case t.State == scheduler.StateReview:
		return reviewWait(w)
	}
	return "", ""
}

// reviewWait is what an open pull request waits on, as afm last noted it.
func reviewWait(w store.PRWait) (string, string) {
	switch w.Kind {
	case store.PRWaitReady:
		return api.WaitMerge, cmp.Or(w.Waits, "ready to merge")
	case store.PRWaitReview:
		return api.WaitApproval, cmp.Or(w.Waits, "waits for a person's approval")
	case store.PRWaitHeld, store.PRWaitStuck, store.PRWaitCircular:
		return api.WaitYou, cmp.Or(w.Waits, "only a person can move it")
	}
	return api.WaitCI, cmp.Or(w.Waits, "CI and afm's review run on its pull request")
}

// perfSteps are a ticket's performance steps that took any time, in the
// order a ticket goes through them.
func perfSteps(tps []api.TicketPerf, key string) []api.WorkStep {
	var out []api.WorkStep
	for _, tp := range tps {
		if tp.Ticket != key {
			continue
		}
		for _, step := range api.Steps {
			if d := tp.Steps[step]; d > 0 {
				out = append(out, api.WorkStep{Step: step, Seconds: int64(d.Seconds())})
			}
		}
	}
	return out
}

func sumSeconds(steps []api.WorkStep) int64 {
	var n int64
	for _, s := range steps {
		n += s.Seconds
	}
	return n
}

// workAgents are the agents of a run's latest sample, each doing what its
// ticket's newest activity says.
func workAgents(run int64, s api.Sample, activity []api.WorkEvent) []api.WorkAgent {
	out := make([]api.WorkAgent, 0, len(s.Agents))
	for _, a := range s.Agents {
		wa := api.WorkAgent{Run: run, Ticket: a.Ticket, Agent: a.Agent, Role: a.Role, Doing: "working"}
		for _, e := range activity { // newest first
			if a.Ticket != "" && e.Ticket == a.Ticket {
				wa.Doing, wa.Since = e.Text, &e.At
				break
			}
		}
		out = append(out, wa)
	}
	return out
}

// usageGauge is the plan's weekly usage as the server last read it.
func (b *backend) usageGauge() api.WorkGauges {
	g := api.WorkGauges{}
	if r := b.planUsage.Reading(); !r.Reading {
		g.Usage = &r.Weekly
	}
	return g
}

// addRunGauges adds a running run's builders, tickets building and the
// tickets its plan holds apart.
func addRunGauges(g api.WorkGauges, r store.Run, part workRunPart) api.WorkGauges {
	g.Builders += part.builders
	g.UsageMax = max(g.UsageMax, r.UsageMax)
	for _, t := range part.tickets {
		g.Building += oneIf(t.Stage == scheduler.StateBuilding)
		if t.Waits == api.WaitPlan {
			g.HeldApart++
			g.Holds = append(g.Holds, api.WorkHold{Run: t.Run, Ticket: t.Key, Why: t.Why})
		}
	}
	return g
}

// machineGauges reads memory and disk from the newest sample of a running
// run, and what a building ticket uses on average.
func machineGauges(g api.WorkGauges, s api.Sample, tickets []api.WorkTicket) api.WorkGauges {
	m := s.Machine
	g.MemoryTotal = m.MemoryTotalBytes
	if m.MemoryTotalBytes > 0 {
		g.MemoryFree = max(m.MemoryTotalBytes-m.MemoryBytes, 0)
	}
	if m.Disk != nil {
		g.DiskFree = m.Disk.HostFree
	}
	var sum, n int64
	for _, tu := range s.Tickets {
		if slices.ContainsFunc(tickets, func(t api.WorkTicket) bool {
			return t.Key == tu.Ticket && t.Run == s.RunID && t.Stage == scheduler.StateBuilding
		}) {
			sum += tu.MemoryBytes
			n++
		}
	}
	if n > 0 {
		g.BuilderMemory = sum / n
	}
	return g
}
