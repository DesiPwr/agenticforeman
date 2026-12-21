package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// week is how far back the week's report looks.
const week = 7 * 24 * time.Hour

// weekRun is one run of the week's report: its morning report and when it
// ended.
type weekRun struct {
	rep   api.Report
	ended time.Time
}

// WeekReport sums up every run that ended in the last seven days. The store
// keeps no end time, so a run ended at its last event, or at its start when
// it wrote none.
func (b *backend) WeekReport(ctx context.Context) (api.WeekReport, error) {
	to := b.now()
	from := to.Add(-week)
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return api.WeekReport{}, err //nolint:wrapcheck // store errors say what failed
	}
	var in []weekRun
	for _, r := range runs {
		if !over(r.State) {
			continue
		}
		evs, err := b.st.ListEvents(ctx, r.ID, 0)
		if err != nil {
			return api.WeekReport{}, err //nolint:wrapcheck // store errors say what failed
		}
		ended := r.StartedAt
		if len(evs) > 0 {
			ended = evs[len(evs)-1].CreatedAt
		}
		if !inWeek(r.State, ended, from, to) {
			continue
		}
		rep, err := b.Report(ctx, api.RunRef(r.ID))
		if err != nil {
			return api.WeekReport{}, err
		}
		in = append(in, weekRun{rep: rep, ended: ended})
	}
	return buildWeek(in, from, to), nil
}

// over reports whether a run in state has ended: planned and running runs
// have not.
func over(state string) bool { return state == store.RunFinished || state == store.RunStopped }

// inWeek reports whether a run in state ended after from and by to.
func inWeek(state string, ended, from, to time.Time) bool {
	return over(state) && ended.After(from) && !ended.After(to)
}

// weekTicket is where a ticket last stood in the week's runs.
type weekTicket struct {
	run   int64
	state string
}

// buildWeek sums up the week's runs. A ticket counts once, by where it
// stood in the latest run that had it, so one stalled and then merged on
// its retry is merged, not still open. Every list starts empty, not nil.
func buildWeek(runs []weekRun, from, to time.Time) api.WeekReport {
	runs = slices.SortedFunc(slices.Values(runs), func(a, b weekRun) int { return cmp.Compare(a.rep.Run.ID, b.rep.Run.ID) })
	w := api.WeekReport{From: from, To: to, Runs: []api.WeekRun{}, Open: []api.WeekTicket{}}
	last := map[string]weekTicket{}
	why := map[string]api.HeldTicket{}
	var toPR []time.Duration
	for _, r := range runs {
		rep := r.rep
		w.Runs = append(w.Runs, api.WeekRun{Run: rep.Run, EndedAt: r.ended, Tickets: len(rep.Tickets),
			Merged: rep.States[scheduler.StateDone], CostUSD: rep.TotalUsage.CostUSD})
		w.CostUSD += rep.TotalUsage.CostUSD
		for _, l := range rep.Lines {
			last[l.Ticket] = weekTicket{run: rep.Run.ID, state: l.State}
			w.CIRounds += l.CIRounds
			if l.TimeToPR > 0 {
				toPR = append(toPR, l.TimeToPR)
			}
		}
		for _, h := range slices.Concat(rep.Held, rep.Stalled) {
			why[h.Ticket] = h
		}
		w.PlanStart = earlier(w.PlanStart, rep.PlanStart)
		w.PlanEnd = later(w.PlanEnd, rep.PlanEnd)
	}
	w.Open = openTickets(last, why)
	for _, t := range last {
		switch t.state {
		case scheduler.StateDone:
			w.Merged++
		case scheduler.StateHeld:
			w.Held++
		case scheduler.StateStalled:
			w.Stalled++
		}
	}
	w.MedianTimeToPR = median(toPR)
	w.Text = weekPage(w, textPage{})
	w.Markdown = weekPage(w, markdownPage{})
	return w
}

// openTickets are the tickets last held or stalled, held first, each in key
// order, with the reason their run's report gave.
func openTickets(last map[string]weekTicket, why map[string]api.HeldTicket) []api.WeekTicket {
	out := []api.WeekTicket{}
	for _, state := range []string{scheduler.StateHeld, scheduler.StateStalled} {
		for _, key := range slices.Sorted(maps.Keys(last)) {
			if t := last[key]; t.state == state {
				h := why[key]
				h.Ticket = key
				out = append(out, api.WeekTicket{Run: t.run, State: state, HeldTicket: h})
			}
		}
	}
	return out
}

func earlier(a, b *api.PlanReading) *api.PlanReading {
	if a == nil || (b != nil && b.At.Before(a.At)) {
		return b
	}
	return a
}

func later(a, b *api.PlanReading) *api.PlanReading {
	if a == nil || (b != nil && b.At.After(a.At)) {
		return b
	}
	return a
}

// median is the middle duration, halfway between the middle two of an even
// count, and zero of none.
func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	slices.Sort(ds)
	mid := len(ds) / 2
	if len(ds)%2 == 1 {
		return ds[mid]
	}
	return (ds[mid-1] + ds[mid]) / 2
}

// weekPage is the week's report: the tickets still open, each run, then
// the week's totals.
func weekPage(w api.WeekReport, p page) string {
	var b strings.Builder
	b.WriteString(p.title("Week to "+w.To.Local().Format("2 Jan"), fmt.Sprintf("%d runs ended from %s to %s",
		len(w.Runs), w.From.Local().Format("2 Jan 15:04"), w.To.Local().Format("2 Jan 15:04"))))
	b.WriteString(stillOpen(w.Open, p))
	b.WriteString(p.section("Runs"))
	b.WriteString(runTable(w.Runs, p))
	b.WriteString(p.section("Totals"))
	b.WriteString(p.item("", fmt.Sprintf("%d merged, %d held, %d stalled", w.Merged, w.Held, w.Stalled)))
	toPR := "No pull requests opened."
	if w.MedianTimeToPR > 0 {
		toPR = "Median time to pull request " + elapsed(w.MedianTimeToPR)
	}
	b.WriteString(p.item("", toPR))
	b.WriteString(p.item("", fmt.Sprintf("%d CI fix rounds", w.CIRounds)))
	b.WriteString(p.item("", fmt.Sprintf("$%.2f at API prices", w.CostUSD)))
	b.WriteString(p.item("", planLine(w.PlanStart, w.PlanEnd)))
	return b.String()
}

func stillOpen(open []api.WeekTicket, p page) string {
	var b strings.Builder
	b.WriteString(p.section("Still open"))
	if len(open) == 0 {
		b.WriteString(p.item("", "Nothing held or stalled."))
		return b.String()
	}
	group := ""
	for _, t := range open {
		if t.State != group {
			group = t.State
			b.WriteString(p.group(map[string]string{scheduler.StateHeld: "Held", scheduler.StateStalled: "Stalled"}[group]))
		}
		b.WriteString(p.item(t.Ticket, fmt.Sprintf("run %d: %s%s", t.Run, cmp.Or(t.Reason, "afm logs says why"), whereKept(t.HeldTicket))))
	}
	return b.String()
}

func runTable(runs []api.WeekRun, p page) string {
	if len(runs) == 0 {
		return p.item("", "No runs ended this week.")
	}
	rows := make([][]string, len(runs))
	for i, r := range runs {
		rows[i] = []string{fmt.Sprint(r.Run.ID), r.Run.Epic, r.Run.State, r.EndedAt.Local().Format("2 Jan 15:04"),
			fmt.Sprint(r.Tickets), fmt.Sprint(r.Merged), fmt.Sprintf("$%.2f", r.CostUSD)}
	}
	return p.table([]string{"Run", "Epic", "State", "Ended", "Tickets", "Merged", "Cost"}, rows)
}
