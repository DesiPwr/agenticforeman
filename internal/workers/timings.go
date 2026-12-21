package workers

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// conductorName is how step timings name the conductor, as the scheduler
// records it (scheduler.Conductor).
const conductorName = "conductor"

// WorkerTimings are the step timings of the tickets machine built, or of
// every ticket when machine is "", each its latest build, oldest first,
// with the machine's speed per repo against the conductor's.
func (s *Service) WorkerTimings(ctx context.Context, machine string) (api.WorkerTimings, error) {
	if machine != "" && machine != conductorName {
		if _, err := s.machine(ctx, machine); err != nil {
			return api.WorkerTimings{}, err
		}
	}
	steps, err := s.cfg.Store.ListTicketSteps(ctx, store.StepFilter{})
	if err != nil {
		return api.WorkerTimings{}, err //nolint:wrapcheck // the store says what it was doing
	}
	all := timingsOf(steps, s.now())
	out := api.WorkerTimings{Machine: machine, Tickets: []api.TicketTiming{}, Speed: []api.RepoSpeed{}}
	for _, t := range all {
		if machine == "" || t.Machine == machine {
			out.Tickets = append(out.Tickets, t)
		}
	}
	if machine != "" && machine != conductorName {
		out.Speed = speedOf(machine, all)
	}
	return out, nil
}

// timingsOf groups steps by run and ticket, keeping each ticket's latest
// build: its steps from its last start on. Open steps run until now.
func timingsOf(steps []store.TicketStep, now time.Time) []api.TicketTiming {
	type key struct {
		run    int64
		ticket string
	}
	var order []key
	byKey := map[key][]store.TicketStep{}
	for _, st := range steps {
		k := key{st.RunID, st.Ticket}
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		if st.Step == store.StepStart {
			byKey[k] = nil
		}
		byKey[k] = append(byKey[k], st)
	}
	out := make([]api.TicketTiming, 0, len(order))
	for _, k := range order {
		build := byKey[k]
		last := build[len(build)-1]
		t := api.TicketTiming{Run: k.run, Ticket: k.ticket, Repo: last.Repo, Machine: last.Machine, Steps: []api.StepTime{},
			Done: last.Step == store.StepPR && last.Outcome == store.StepDone}
		for _, st := range build {
			end := st.EndedAt
			var ended *time.Time
			if end.IsZero() {
				end = now
			} else {
				ended = &st.EndedAt
			}
			secs := end.Sub(st.StartedAt).Seconds()
			t.Steps = append(t.Steps, api.StepTime{Step: st.Step, StartedAt: st.StartedAt, EndedAt: ended, Seconds: secs, Outcome: st.Outcome})
			t.Seconds += secs
		}
		out = append(out, t)
	}
	return out
}

// speedOf is machine's average minutes per finished ticket in each repo it
// built, against the conductor's in the same repo, by repo.
func speedOf(machine string, all []api.TicketTiming) []api.RepoSpeed {
	type sum struct {
		n       int
		seconds float64
	}
	mine, conductor := map[string]*sum{}, map[string]*sum{}
	add := func(m map[string]*sum, t api.TicketTiming) {
		if m[t.Repo] == nil {
			m[t.Repo] = &sum{}
		}
		m[t.Repo].n++
		m[t.Repo].seconds += t.Seconds
	}
	for _, t := range all {
		switch {
		case !t.Done:
		case t.Machine == machine:
			add(mine, t)
		case t.Machine == conductorName:
			add(conductor, t)
		}
	}
	out := []api.RepoSpeed{}
	for repo, m := range mine {
		sp := api.RepoSpeed{Repo: repo, Tickets: m.n, Minutes: m.seconds / 60 / float64(m.n)}
		if c := conductor[repo]; c != nil {
			sp.ConductorTickets, sp.ConductorMinutes = c.n, c.seconds/60/float64(c.n)
		}
		sp.Says = speedSays(machine, sp)
		out = append(out, sp)
	}
	slices.SortFunc(out, func(a, b api.RepoSpeed) int { return compareStrings(a.Repo, b.Repo) })
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func speedSays(machine string, sp api.RepoSpeed) string {
	here := fmt.Sprintf("%s: %.0f min a ticket on %s over %d", sp.Repo, sp.Minutes, machine, sp.Tickets)
	if sp.ConductorTickets == 0 || sp.Minutes == 0 {
		return here + fmt.Sprintf("; no ticket of %s built on the conductor to compare with yet", sp.Repo)
	}
	ratio := sp.ConductorMinutes / sp.Minutes
	how := fmt.Sprintf("%.1fx as fast as the conductor", ratio)
	if ratio < 1 {
		how = fmt.Sprintf("%.1fx as slow as the conductor", 1/ratio)
	}
	return fmt.Sprintf("%s, %.0f min on the conductor over %d: %s", here, sp.ConductorMinutes, sp.ConductorTickets, how)
}
