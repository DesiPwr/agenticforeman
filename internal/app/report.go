package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// reportInput is everything a run's report is made from, as the store
// keeps it. plan is the run's approved plan, nil when it has none, and
// approved when a person approved it.
type reportInput struct {
	run       store.Run
	tickets   []store.Ticket
	events    []store.Event
	plan      *plan.Plan
	approved  time.Time
	questions []api.Question
	usage     runUsage
	peaks     api.RunResources
	samples   []resources.Sample
	sessions  []store.Session
	builders  int
	maxAgents int
}

// perf is the run as its performance is read.
func (in reportInput) perf() perfRun {
	return perfRun{run: in.run, tickets: in.tickets, events: in.events, sessions: in.sessions, usage: in.usage.tickets,
		samples: in.samples, builders: in.builders, maxAgents: in.maxAgents}
}

// buildReport makes the morning report: what needs a person, each ticket's
// line, and the run's totals, as data and as the terminal and Markdown
// pages. now is when it is read, for how long pull requests have waited.
// Every list starts empty, not nil, so a client reads [] rather than null.
func buildReport(in reportInput, now time.Time) api.Report {
	rep := api.Report{
		Run: toRun(in.run), Tickets: toTickets(in.tickets), States: map[string]int{}, Events: len(in.events),
		Ready: []api.ReadyPR{}, Held: []api.HeldTicket{}, Stalled: []api.HeldTicket{},
		Questions: openQuestions(in.questions), Lines: []api.TicketLine{},
		Usage: in.usage.rows, TicketUsage: in.usage.tickets, TotalUsage: in.usage.total, Resources: in.peaks.Tickets,
	}
	byTicket := map[string][]store.Event{}
	for _, e := range in.events {
		byTicket[e.Subject] = append(byTicket[e.Subject], e)
	}
	for _, t := range in.tickets {
		evs := byTicket[t.Key]
		rep.States[t.State]++
		ci, ciRounds := scheduler.CIState(evs)
		switch t.State {
		case scheduler.StateReview:
			if t.PR != 0 {
				rep.Ready = append(rep.Ready, api.ReadyPR{Ticket: t.Key, PR: t.PR, CI: ci, OpenedAt: t.PROpenedAt})
			}
		case scheduler.StateHeld:
			rep.Held = append(rep.Held, held(t, evs, in.plan))
		case scheduler.StateStalled:
			rep.Stalled = append(rep.Stalled, stalled(t, evs))
		}
		line := ticketLine(t, ciRounds, in.usage, in.peaks)
		line.Title, line.Repo = planTitle(in.plan, t.Key), cmp.Or(t.Repo, in.run.Repo)
		rep.Lines = append(rep.Lines, line)
		// A merged ticket is done for good, so its last change is its merge.
		if t.State == scheduler.StateDone && (rep.LastMerged == nil || t.UpdatedAt.After(*rep.LastMerged)) {
			at := t.UpdatedAt
			rep.LastMerged = &at
		}
	}
	if !in.approved.IsZero() {
		rep.PlanApproved = &in.approved
	}
	rep.Waiting = waitingFor(in.run, in.tickets)
	rep.PlanStart, rep.PlanEnd = planSpan(in.samples)
	rep.Performance = buildPerformance([]perfRun{in.perf()})
	record := runRecord(in.plan, in.events)
	rep.Pairs = apiPairs(record)
	rep.Text = reportPage(rep, textPage{}, now) + reportDetail(in) + plan.RecordText(record)
	rep.Markdown = reportPage(rep, markdownPage{}, now) + plan.RecordText(record)
	return rep
}

// waitingFor is decision.WaitingForYou when the run is running, nothing in
// it builds, and a ticket waits for a person's decision: the run is kept
// going for that answer, so the board says who it waits for.
func waitingFor(run store.Run, tickets []store.Ticket) string {
	if run.State != store.RunRunning || slices.ContainsFunc(tickets, func(t store.Ticket) bool { return t.State == scheduler.StateBuilding }) {
		return ""
	}
	if slices.ContainsFunc(tickets, func(t store.Ticket) bool { return strings.HasPrefix(t.Waits, decision.WaitingForYou) }) {
		return decision.WaitingForYou
	}
	return ""
}

// openQuestions are the questions to the operator nobody has read.
func openQuestions(qs []api.Question) []api.Question {
	out := []api.Question{}
	for _, q := range qs {
		if q.To == operator && q.State == "open" {
			out = append(out, q)
		}
	}
	return out
}

// held says why afm holds a ticket for a person. A stall decided as held or
// split says why itself; otherwise the plan does, the capacity checks, or
// what the ticket still waited for when the run ended. The scheduler logs
// the other reasons (one no producer will freeze) without recording them,
// so those point at the log.
func held(t store.Ticket, evs []store.Event, p *plan.Plan) api.HeldTicket {
	h := stalled(t, evs)
	// A decision's wait for another ticket's merge is newer than the stall
	// that held it for the decision.
	if _, ok := scheduler.DecisionMergeWait(t.Waits); ok {
		h.Reason = t.Waits
		return h
	}
	if st, _ := scheduler.StallState(evs); st == scheduler.StallHeld || st == scheduler.StallSplit {
		return h
	}
	room, roomWhy := scheduler.CapacityState(evs)
	switch why, ok := planHeld(p, t.Key); {
	case ok:
		h.Reason = why
	case room == scheduler.CapacityWaiting && roomWhy != "":
		h.Reason = "waits for capacity: " + roomWhy
	case t.Waits != "":
		h.Reason = t.Waits
	default:
		h.Reason = "held by afm; afm logs says why"
	}
	return h
}

// planHeld is the approved plan's reason for holding key, as the scheduler
// reads it: held for a person, or not in the plan at all.
func planHeld(p *plan.Plan, key string) (string, bool) {
	if p == nil {
		return "", false
	}
	if why, ok := p.Held(key); ok {
		return why, true
	}
	if !p.Planned(key) {
		return "not in the approved plan; plan and approve it again with afm plan", true
	}
	return "", false
}

// stalled says why a ticket stalled and where its work is kept.
func stalled(t store.Ticket, evs []store.Event) api.HeldTicket {
	_, why := scheduler.StallState(evs)
	h := api.HeldTicket{Ticket: t.Key, PR: t.PR, Reason: cmp.Or(why, "stalled; afm logs says why")}
	h.Ref, h.Kept = keptWork(evs)
	return h
}

// keptBody is the part of a stall or CI event's body that says where a
// ticket's work is kept: the recovery ref and the worktree.
type keptBody struct {
	Ref  string `json:"ref"`
	Kept string `json:"kept"`
}

// keptWork reads the newest recovery ref and worktree a ticket's stall and
// CI events name.
func keptWork(evs []store.Event) (ref, kept string) {
	for _, e := range evs {
		var b keptBody
		if json.Unmarshal([]byte(e.Body), &b) != nil {
			continue
		}
		ref, kept = cmp.Or(b.Ref, ref), cmp.Or(b.Kept, kept)
	}
	return ref, kept
}

// ticketLine is a ticket's row: its time to pull request, its review and CI
// rounds, what its agents cost and its peak memory.
// planTitle is a ticket's title in the approved plan, empty without one.
func planTitle(p *plan.Plan, key string) string {
	if p == nil {
		return ""
	}
	for _, e := range p.Tickets {
		if e.Key == key {
			return e.Title
		}
	}
	return ""
}

func ticketLine(t store.Ticket, ciRounds int, u runUsage, peaks api.RunResources) api.TicketLine {
	l := api.TicketLine{Ticket: t.Key, State: t.State, WaitReason: t.Waits, MovedTo: t.MovedTo, PR: t.PR, CIRounds: ciRounds}
	if t.PR != 0 && !t.PROpenedAt.IsZero() && !t.StartedAt.IsZero() {
		l.TimeToPR = t.PROpenedAt.Sub(t.StartedAt)
	}
	for _, r := range u.rows {
		if r.Ticket != t.Key {
			continue
		}
		l.CostUSD += r.CostUSD
		if r.Role == hub.RoleReviewer {
			l.ReviewRounds += r.Turns
		}
	}
	for _, p := range peaks.Tickets {
		if p.Ticket == t.Key {
			l.PeakMemory = p.PeakMemory
		}
	}
	return l
}

// planSpan is the plan's usage at the first and last samples that had a
// reading.
func planSpan(samples []resources.Sample) (start, end *api.PlanReading) {
	for _, s := range samples {
		if s.Plan == nil {
			continue
		}
		r := &api.PlanReading{At: s.At, Current: s.Plan.Current, Weekly: s.Plan.Weekly}
		if start == nil {
			start = r
		}
		end = r
	}
	return start, end
}

// reportDetail is the terminal page's tail: agent usage by role, each
// ticket's resource peaks and its checks' waits on builder commands, for
// tuning rather than for the morning.
func reportDetail(in reportInput) string {
	var b strings.Builder
	in.usage.write(&b)
	writeResources(&b, in.peaks)
	writeWaits(&b, in.events)
	return b.String()
}

// elapsed is a duration as the status table gives it: minutes, or hours and
// minutes.
func elapsed(d time.Duration) string {
	d = max(d, 0).Truncate(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}
