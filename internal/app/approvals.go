package app

import (
	"context"
	"maps"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// approvalWait is a pull request waiting only on a person's approval as
// the epic page leads with it, saying how many tickets approving it
// unblocks.
func (b *backend) approvalWait(ctx context.Context, w prWait) (api.ApprovalWait, error) {
	tickets, err := b.st.ListTickets(ctx, w.o.run.ID)
	if err != nil {
		return api.ApprovalWait{}, err //nolint:wrapcheck // the store says what it was doing
	}
	ended := map[string]bool{}
	for _, t := range tickets {
		ended[t.Key] = slices.Contains(endStates, t.State)
	}
	since := w.rec.Since
	return api.ApprovalWait{Run: w.o.run.ID, Ticket: w.o.ticket.Key, PR: w.o.ticket.PR, URL: w.pull.URL, Title: w.pull.Title,
		Since: &since, Unblocks: unblocks(w.o.plan, w.o.ticket.Key, ended)}, nil
}

// unblocks is how many of p's tickets not yet ended wait for key, directly
// or through other tickets: blocked by it, building on it, or using a
// contract it writes.
func unblocks(p *plan.Plan, key string, ended map[string]bool) int {
	if p == nil {
		return 0
	}
	waiting := map[string]bool{key: true}
	for grew := true; grew; {
		grew = false
		for _, e := range p.Tickets {
			if !waiting[e.Key] && slices.ContainsFunc(slices.Collect(maps.Keys(waiting)), func(k string) bool { return waitsFor(p, e, k) }) {
				waiting[e.Key], grew = true, true
			}
		}
	}
	n := 0
	for k := range waiting {
		if k != key && !ended[k] {
			n++
		}
	}
	return n
}

// waitsFor is whether e, by its plan p, waits for key to merge: key
// blocks it or it builds on key, or it uses a contract key writes.
func waitsFor(p *plan.Plan, e plan.Entry, key string) bool {
	if slices.Contains(slices.Concat(e.DependsOn, e.BuildsOn, e.WaitsForTickets), key) {
		return true
	}
	k, ok := p.Ticket(key)
	if !ok {
		return false
	}
	for _, c := range e.Consumes {
		used := p.SurfaceOf(e.Ticket, c)
		if slices.ContainsFunc(k.Produces, func(s string) bool { return p.SurfaceOf(k.Ticket, s) == used }) {
			return true
		}
	}
	return false
}
