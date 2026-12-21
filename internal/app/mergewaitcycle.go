package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// lineWaits are the tickets each ticket of line waits on, by key: those
// its waits say, of every kind (to merge, its blockers, its conflict set,
// a lease), then the blockers its plan names that are still in the line.
func lineWaits(line []openPR) map[string][]scheduler.Wait {
	in := map[string]bool{}
	for _, o := range line {
		in[o.ticket.Key] = true
	}
	out := map[string][]scheduler.Wait{}
	for _, o := range line {
		ws := scheduler.WaitsOn(o.ticket.Waits)
		for _, k := range planBlockers(o) {
			if in[k] && !slices.ContainsFunc(ws, func(w scheduler.Wait) bool { return w.Key == k }) {
				ws = append(ws, scheduler.Wait{Key: k, Says: "is blocked by " + k})
			}
		}
		if len(ws) > 0 {
			out[o.ticket.Key] = ws
		}
	}
	return out
}

// planBlockers are the tickets o's plan says block it.
func planBlockers(o openPR) []string {
	if o.plan == nil {
		return nil
	}
	e, ok := o.plan.Ticket(o.ticket.Key)
	if !ok {
		return nil
	}
	return slices.Concat(e.DependsOn, e.WaitsForTickets)
}

// withGraph adds to waits what each run of line's wait graph says a
// ticket of the line waits on, which the scheduler recorded: the merge
// line reads the same graph as the scheduler. A graph that
// cannot be read is logged and adds nothing.
func (b *backend) withGraph(ctx context.Context, line []openPR, waits map[string][]scheduler.Wait) map[string][]scheduler.Wait {
	in := map[string]bool{}
	runs := map[int64]bool{}
	for _, o := range line {
		in[o.ticket.Key] = true
		runs[o.run.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(runs)) {
		evs, err := b.st.ListKindEvents(ctx, id, scheduler.EventWaitGraph)
		if err != nil {
			b.cfg.Log.Warn("read the run's wait graph for the merge line", "run", id, "err", err)
			continue
		}
		for _, e := range scheduler.WaitGraphOf(evs).Edges() {
			if in[e.From] && !slices.ContainsFunc(waits[e.From], func(w scheduler.Wait) bool { return w.Key == e.To }) {
				waits[e.From] = append(waits[e.From], scheduler.Wait{Key: e.To, Says: e.Says})
			}
		}
	}
	return waits
}

// waitPath is how from waits on to, directly or through others, as
// "<from> waits for its blocker <x>, which waits for <to> to merge"; ""
// when it does not. Waiting on from would then hold both forever. It
// walks waits as they are, not a graph that refuses cycles, as the words
// tickets carry may hold one.
func waitPath(waits map[string][]scheduler.Wait, from, to string) string {
	seen := map[string]bool{}
	var walk func(k string) []string
	walk = func(k string) []string {
		if seen[k] {
			return nil
		}
		seen[k] = true
		for _, next := range waits[k] {
			if next.Key == to {
				return []string{next.Says}
			}
			if rest := walk(next.Key); rest != nil {
				return append([]string{next.Says}, rest...)
			}
		}
		return nil
	}
	path := walk(from)
	if path == nil {
		return ""
	}
	return from + " " + strings.Join(path, ", which ")
}

// sayWaitCycle records, once per pair, that o goes before s, which stepped
// out of the line waiting on o as path says.
func (b *backend) sayWaitCycle(ctx context.Context, o openPR, s stepped, path string) {
	body := fmt.Sprintf("goes before %s, which stepped out of the merge line (%s): %s, so waiting on it would hold both forever",
		s.ticket.Key, s.why, path)
	evs, err := b.st.ListKindEvents(ctx, o.run.ID, EventLineWaitCycle)
	if err != nil {
		b.cfg.Log.Warn("read the merge line's wait cycles", "ticket", o.ticket.Key, "err", err)
		return
	}
	if slices.ContainsFunc(evs, func(e store.Event) bool { return e.Subject == o.ticket.Key && e.Body == body }) {
		return
	}
	if _, err := b.st.AppendEvent(ctx, store.Event{RunID: o.run.ID, Kind: EventLineWaitCycle, Subject: o.ticket.Key, Body: body}); err != nil {
		b.cfg.Log.Warn("record a merge line wait cycle", "ticket", o.ticket.Key, "err", err)
		return
	}
	b.cfg.Log.Info("the merge line does not wait on a ticket that waits for it to merge",
		"repo", o.repo(), "first", o.ticket.Key, "over", s.ticket.Key, "why", path)
}
