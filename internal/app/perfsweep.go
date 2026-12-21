package app

import (
	"cmp"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// sweep walks the wall clock from from to to, stretch by stretch between
// any two steps changing, and splits it: working when a ticket is in a
// working step, else waiting on people when one waits for a person, else
// neither. It splits the builders' idle time the same way: idle with a
// ticket waiting for capacity, else with one the plan holds back (a queued
// ticket with a free builder waits only for its blockers or conflict set),
// else with nothing left to start.
func sweep(p *api.Performance, segs []segment, from, to time.Time) {
	cuts := []time.Time{from, to}
	for _, s := range segs {
		for _, t := range []time.Time{s.from, s.to} {
			if t.After(from) && t.Before(to) {
				cuts = append(cuts, t)
			}
		}
	}
	slices.SortFunc(cuts, func(a, b time.Time) int { return a.Compare(b) })
	cuts = slices.CompactFunc(cuts, func(a, b time.Time) bool { return a.Equal(b) })
	var idle [3]time.Duration // plan, capacity, no work
	for i := 1; i < len(cuts); i++ {
		m, d := momentAt(segs, cuts[i-1]), cuts[i].Sub(cuts[i-1])
		switch {
		case m.working:
			p.Working += d
		case m.people:
			p.WaitingOnPeople += d
		default:
			p.Neither += d
		}
		free := time.Duration(max(p.Concurrency.Builders-m.busy, 0)) * d
		switch {
		case m.capacity:
			idle[1] += free
		case m.plan:
			idle[0] += free
		default:
			idle[2] += free
		}
	}
	whole := float64(time.Duration(p.Concurrency.Builders) * to.Sub(from))
	if whole > 0 {
		c := &p.Concurrency
		c.IdlePlan, c.IdleCapacity, c.IdleNoWork = float64(idle[0])/whole, float64(idle[1])/whole, float64(idle[2])/whole
	}
}

// moment is what the tickets were doing at one moment: whether any was in
// a working step, waiting on a person, queued on the plan or for capacity,
// and how many held a builder.
type moment struct {
	working, people, plan, capacity bool
	busy                            int
}

func momentAt(segs []segment, at time.Time) moment {
	var m moment
	for _, s := range segs {
		if s.from.After(at) || !s.to.After(at) {
			continue
		}
		m.working = m.working || slices.Contains(workingSteps, s.step)
		m.people = m.people || slices.Contains(peopleSteps, s.step)
		m.plan = m.plan || (s.step == api.StepQueued && s.reason == queuedPlan)
		m.capacity = m.capacity || (s.step == api.StepQueued && s.reason == queuedCapacity)
		if slices.Contains(builderSteps, s.step) {
			m.busy++
		}
	}
	return m
}

// agentPeaks are the average and peak agents running at once over the
// samples.
func agentPeaks(c *api.Concurrency, samples []api.Sample) {
	total := 0
	for _, s := range samples {
		total += len(s.Agents)
		c.PeakAgents = max(c.PeakAgents, len(s.Agents))
	}
	if len(samples) > 0 {
		c.AvgAgents = float64(total) / float64(len(samples))
	}
}

// machinePeaks are the machine's size, its peak and average use, and each
// ticket stack's peak memory over the samples.
func machinePeaks(samples []api.Sample) api.PerfResources {
	r := api.PerfResources{Samples: len(samples), Stacks: []api.StackPeak{}}
	if len(samples) == 0 {
		return r
	}
	var cpu float64
	var mem int64
	stacks := map[string]int64{}
	for _, s := range samples {
		m := s.Machine
		r.CPUs, r.MemoryBytes = max(r.CPUs, m.CPUs), max(r.MemoryBytes, m.MemoryTotalBytes)
		if m.Docker != nil {
			r.DockerBytes = max(r.DockerBytes, m.Docker.TotalBytes)
		}
		r.PeakCPU, r.PeakMemory = max(r.PeakCPU, m.CPUPercent), max(r.PeakMemory, m.MemoryBytes)
		cpu, mem = cpu+m.CPUPercent, mem+m.MemoryBytes
		for _, t := range s.Tickets {
			if t.Stack.MemoryBytes > 0 {
				stacks[t.Ticket] = max(stacks[t.Ticket], t.Stack.MemoryBytes)
			}
		}
	}
	r.AvgCPU, r.AvgMemory = cpu/float64(len(samples)), mem/int64(len(samples))
	for key, peak := range stacks {
		r.Stacks = append(r.Stacks, api.StackPeak{Ticket: key, PeakMemory: peak})
	}
	slices.SortFunc(r.Stacks, func(a, b api.StackPeak) int {
		return cmp.Or(cmp.Compare(b.PeakMemory, a.PeakMemory), cmp.Compare(a.Ticket, b.Ticket))
	})
	return r
}
