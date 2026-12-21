package app

import (
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// stepHeads are the per-ticket table's step columns.
var stepHeads = map[string]string{
	api.StepBuild: "Build", api.StepChecks: "Checks", api.StepQA: "QA", api.StepReview: "Review", api.StepCI: "CI",
	api.StepApproval: "Approval", api.StepMerge: "Merge", api.StepHeld: "Held", api.StepStalled: "Stalled", api.StepQueued: "Queued",
}

// performancePage is the report's Performance section: the wall clock and
// how it was spent, each ticket's steps, concurrency, resources, and the
// time lost to stalls apart.
func performancePage(perf api.Performance, p page) string {
	var b strings.Builder
	b.WriteString(p.section("Performance"))
	if perf.From == nil {
		b.WriteString(p.item("", "No ticket has started building."))
		return b.String()
	}
	b.WriteString(p.item("", fmt.Sprintf("Wall clock %s, from the first build at %s to %s at %s", elapsed(perf.WallClock),
		perf.From.Local().Format("2 Jan 15:04"), lastLabel(perf), perf.To.Local().Format("2 Jan 15:04"))))
	b.WriteString(p.item("", fmt.Sprintf("Working %s, waiting on people %s, neither %s",
		elapsed(perf.Working), elapsed(perf.WaitingOnPeople), elapsed(perf.Neither))))
	b.WriteString(p.item("", fmt.Sprintf("Summed over tickets: %s working, %s waiting on people, %s stalled for afm reasons",
		elapsed(perf.TicketWorking), elapsed(perf.TicketWaiting), elapsed(perf.TicketStalled))))
	b.WriteString(p.item("", fmt.Sprintf("Tickets finished: %d, %.1f per day of working time", perf.Finished, perf.TicketsPerDay)))
	b.WriteString(p.group("Per ticket, slowest first"))
	b.WriteString(perfTable(perf.Tickets, p))
	b.WriteString(p.group("Concurrency"))
	b.WriteString(concurrency(perf.Concurrency, p))
	b.WriteString(p.group("Resources"))
	b.WriteString(perfResources(perf.Resources, p))
	b.WriteString(p.group("Lost to stalls"))
	b.WriteString(stallLines(perf.Stalls, p))
	return b.String()
}

func lastLabel(perf api.Performance) string {
	if perf.Finished == 0 {
		return "the last event"
	}
	return "the last merge"
}

func perfTable(tickets []api.TicketPerf, p page) string {
	head := []string{"Ticket", "Total"}
	for _, s := range api.Steps {
		head = append(head, stepHeads[s])
	}
	head = append(head, "Slowest", "CI rounds", "Cost")
	rows := make([][]string, len(tickets))
	for i, t := range tickets {
		row := []string{t.Ticket, elapsed(t.Total)}
		for _, s := range api.Steps {
			row = append(row, dashIfZero(t.Steps[s] != 0, elapsed(t.Steps[s])))
		}
		rows[i] = append(row, stepHeads[t.Slowest], fmt.Sprint(t.CIRounds), fmt.Sprintf("$%.2f", t.CostUSD))
	}
	return p.table(head, rows)
}

func concurrency(c api.Concurrency, p page) string {
	idle := c.IdlePlan + c.IdleCapacity + c.IdleNoWork
	return p.item("", fmt.Sprintf("%d builders and %d agents allowed; %.1f agents running on average, %d at peak",
		c.Builders, c.MaxAgents, c.AvgAgents, c.PeakAgents)) +
		p.item("", fmt.Sprintf("Builders idle %s of their time: %s held back by the plan's blockers or conflict sets, "+
			"%s waiting for capacity, %s with nothing left to start", pct(idle), pct(c.IdlePlan), pct(c.IdleCapacity), pct(c.IdleNoWork)))
}

func pct(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }

func perfResources(r api.PerfResources, p page) string {
	if r.Samples == 0 {
		return p.item("", "No resource samples.")
	}
	docker := "no Docker allowance read"
	if r.DockerBytes > 0 {
		docker = "Docker " + resources.FormatBytes(r.DockerBytes)
	}
	out := p.item("", fmt.Sprintf("Machine: %d CPUs, %s memory, %s", r.CPUs, resources.FormatBytes(r.MemoryBytes), docker)) +
		p.item("", fmt.Sprintf("CPU %.0f%% peak, %.0f%% average; memory %s peak, %s average (over %d samples)",
			r.PeakCPU, r.AvgCPU, resources.FormatBytes(r.PeakMemory), resources.FormatBytes(r.AvgMemory), r.Samples))
	for _, s := range r.Stacks {
		out += p.item(s.Ticket, "stack peak memory "+resources.FormatBytes(s.PeakMemory))
	}
	return out
}

func stallLines(stalls []api.StallLoss, p page) string {
	if len(stalls) == 0 {
		return p.item("", "Nothing lost to stalls.")
	}
	var out string
	for _, s := range stalls {
		out += p.item(s.Ticket, elapsed(s.Lost)+": "+s.Reason)
	}
	return out
}
