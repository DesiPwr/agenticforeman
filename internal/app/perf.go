package app

import (
	"cmp"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// perfRun is one run as its performance is read from the store: its
// tickets, events and agent sessions, each ticket's summed agent usage, its
// resource samples, and the builders and agents it allowed.
type perfRun struct {
	run       store.Run
	tickets   []store.Ticket
	events    []store.Event
	sessions  []store.Session
	usage     []api.Usage
	samples   []api.Sample
	builders  int
	maxAgents int
}

// segment is a stretch of one ticket's time in one step. pre marks the
// queued time before it first started, which counts towards why builders
// sat idle but not towards the ticket's own time.
type segment struct {
	ticket, step, reason string
	from, to             time.Time
	pre                  bool
}

// Why a queued ticket waits, for the idle split.
const (
	queuedPlan     = "plan"
	queuedCapacity = "capacity"
)

// buildPerformance puts a run's, or an epic's runs', stored events,
// sessions and samples together into its performance.
func buildPerformance(runs []perfRun) api.Performance {
	p := api.Performance{Tickets: []api.TicketPerf{}, Stalls: []api.StallLoss{}}
	var segs []segment
	var lastMerge, lastEvent time.Time
	tickets := map[string]*api.TicketPerf{}
	for _, r := range runs {
		end := runEnd(r)
		lastEvent = laterOf(lastEvent, end)
		byTicket := eventsByTicket(r.events)
		for _, key := range ticketKeys(r) {
			evs := byTicket[key]
			ts, merged := ticketSegments(key, ticketMarkers(key, evs, r), end)
			segs = append(segs, ts...)
			if !merged.IsZero() {
				p.Finished++
				lastMerge = laterOf(lastMerge, merged)
			}
			addTicket(tickets, key, ts, evs, r)
		}
		p.Concurrency.Builders = max(p.Concurrency.Builders, r.builders)
		p.Concurrency.MaxAgents = max(p.Concurrency.MaxAgents, r.maxAgents)
	}
	p.Tickets, p.Stalls = sortedTickets(tickets), stalls(segs)
	for _, tp := range p.Tickets {
		p.TicketWorking += sumSteps(tp.Steps, workingSteps)
		p.TicketWaiting += sumSteps(tp.Steps, peopleSteps)
		p.TicketStalled += tp.Steps[api.StepStalled]
	}
	from, ok := firstBuild(segs)
	if ok {
		to := cmp.Or(lastMerge, lastEvent)
		p.From, p.To, p.WallClock = &from, &to, to.Sub(from)
		sweep(&p, segs, from, to)
	}
	if p.Working > 0 {
		p.TicketsPerDay = float64(p.Finished) / p.Working.Hours() * 24
	}
	var samples []api.Sample
	for _, r := range runs {
		samples = append(samples, r.samples...)
	}
	agentPeaks(&p.Concurrency, samples)
	p.Resources = machinePeaks(samples)
	return p
}

var (
	workingSteps = []string{api.StepBuild, api.StepChecks, api.StepQA, api.StepReview, api.StepCI, api.StepMerge}
	peopleSteps  = []string{api.StepApproval, api.StepHeld}
	// builderSteps hold a builder: it waits through its ticket's QA and
	// review, and is free once the pull request is open.
	builderSteps = []string{api.StepBuild, api.StepChecks, api.StepQA, api.StepReview}
)

func sumSteps(steps map[string]time.Duration, which []string) time.Duration {
	var d time.Duration
	for _, s := range which {
		d += steps[s]
	}
	return d
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// runEnd is the run's last event or session, its start with none: an
// unfinished ticket's last step lasts until then.
func runEnd(r perfRun) time.Time {
	end := r.run.StartedAt
	for _, e := range r.events {
		end = laterOf(end, e.CreatedAt)
	}
	for _, s := range r.sessions {
		end = laterOf(end, s.CreatedAt)
	}
	return end
}

// ticketKeys are the run's tickets and any ticket an agent session was on,
// in the order first seen.
func ticketKeys(r perfRun) []string {
	var keys []string
	for _, t := range r.tickets {
		keys = append(keys, t.Key)
	}
	for _, s := range r.sessions {
		if s.TicketKey != "" && !slices.Contains(keys, s.TicketKey) {
			keys = append(keys, s.TicketKey)
		}
	}
	return keys
}

// ticketSegments turns a ticket's markers into its steps, each lasting to
// the next marker that changes step. A merge or a closed pull request ends
// the last step; otherwise it lasts to end. merged is when it merged, zero
// when it did not.
func ticketSegments(key string, ms []marker, end time.Time) (segs []segment, merged time.Time) {
	var cur *segment
	started := false
	closeAt := func(at time.Time) {
		if cur != nil {
			cur.to = at
			segs = append(segs, *cur)
			cur = nil
		}
	}
	for _, m := range ms {
		if m.end != "" {
			closeAt(m.at)
			if m.end == endMerged {
				merged = m.at
			}
			return segs, merged
		}
		if cur != nil && cur.step == m.step && (m.step != api.StepQueued || cur.reason == m.reason) {
			continue
		}
		closeAt(m.at)
		started = started || m.step != api.StepQueued
		cur = &segment{ticket: key, step: m.step, reason: m.reason, from: m.at, pre: !started}
	}
	closeAt(laterOf(end, lastAt(ms)))
	return segs, merged
}

func lastAt(ms []marker) time.Time {
	if len(ms) == 0 {
		return time.Time{}
	}
	return ms[len(ms)-1].at
}

// addTicket adds a ticket's steps in one run to its line, so a ticket
// built again in a later run of the epic keeps one line. evs are the run's
// events about key.
func addTicket(lines map[string]*api.TicketPerf, key string, segs []segment, evs []store.Event, r perfRun) {
	tp, ok := lines[key]
	if !ok {
		tp = &api.TicketPerf{Ticket: key, Steps: map[string]time.Duration{}}
		lines[key] = tp
	}
	for _, s := range segs {
		if s.pre {
			continue
		}
		d := s.to.Sub(s.from)
		tp.Steps[s.step] += d
		tp.Total += d
	}
	_, rounds := scheduler.CIState(evs)
	tp.CIRounds += rounds
	for _, u := range r.usage {
		if u.Ticket == key {
			tp.CostUSD += u.CostUSD
		}
	}
}

// sortedTickets are the lines of tickets that started, slowest first, each
// naming its slowest step.
func sortedTickets(lines map[string]*api.TicketPerf) []api.TicketPerf {
	out := []api.TicketPerf{}
	for _, tp := range lines {
		if tp.Total == 0 {
			continue
		}
		for _, s := range api.Steps {
			if tp.Steps[s] > tp.Steps[tp.Slowest] {
				tp.Slowest = s
			}
		}
		out = append(out, *tp)
	}
	slices.SortFunc(out, func(a, b api.TicketPerf) int {
		return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.Ticket, b.Ticket))
	})
	return out
}

// stalls are the stretches tickets lost stalled, longest first.
func stalls(segs []segment) []api.StallLoss {
	out := []api.StallLoss{}
	for _, s := range segs {
		if s.step == api.StepStalled && !s.pre {
			out = append(out, api.StallLoss{Ticket: s.ticket, Reason: cmp.Or(s.reason, "stalled; afm logs says why"), Lost: s.to.Sub(s.from)})
		}
	}
	slices.SortStableFunc(out, func(a, b api.StallLoss) int { return cmp.Compare(b.Lost, a.Lost) })
	return out
}

func firstBuild(segs []segment) (time.Time, bool) {
	var first time.Time
	for _, s := range segs {
		if !s.pre && (first.IsZero() || s.from.Before(first)) {
			first = s.from
		}
	}
	return first, !first.IsZero()
}
