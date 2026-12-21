package plan

import "slices"

// Moved is a ticket that joined the run placed after Open, whose pull
// request was open as it joined.
type Moved struct {
	Joiner string
	Open   string
}

// WithJoinedAfter is p told, for each ticket that joined the run, the
// tickets whose pull request was open as it joined. A plan saved before
// afm recorded them, or by a run that did not, still made an open pull
// request wait on a later joiner; with them recorded the open one waits on
// none of the joiner's contracts and goes first in build order.
// Tickets p does not plan and a ticket itself are ignored. moved is what is
// new, joiner by joiner in key order; when nothing is, p is returned as it
// was. The build order kept is p's, with each joiner moved after the open
// ones, and contracts frozen in p stay frozen.
func (p Plan) WithJoinedAfter(open map[string][]string) (Plan, []Moved) {
	tickets := make([]Ticket, len(p.Tickets))
	var moved []Moved
	for i, e := range p.Tickets {
		tickets[i] = e.Ticket
		for _, k := range open[e.Key] {
			if k == e.Key || !p.Planned(k) || slices.Contains(tickets[i].JoinedAfter, k) {
				continue
			}
			tickets[i].JoinedAfter = append(slices.Clone(tickets[i].JoinedAfter), k)
			moved = append(moved, Moved{Joiner: e.Key, Open: k})
		}
	}
	if len(moved) == 0 {
		return p, nil
	}
	slices.SortStableFunc(moved, func(a, b Moved) int { return compareKeys(a.Joiner, b.Joiner) })
	d := Derive(p.Surfaces, tickets, p.frozenNow())
	out := p
	out.Tickets = d.Tickets
	for i, e := range out.Tickets {
		if old, ok := p.Ticket(e.Key); ok {
			out.Tickets[i].Branch, out.Tickets[i].PRTitle = old.Branch, old.PRTitle
		}
	}
	out.ConflictSets = d.ConflictSets
	out.Order = joinersAfter(slices.Clone(p.Order), out.Tickets)
	return out, moved
}

// frozenNow is the contracts p takes as frozen: consumed by a ticket that
// neither waits for them nor builds on the base's.
func (p Plan) frozenNow() map[string]bool {
	out := map[string]bool{}
	for _, e := range p.Tickets {
		for _, s := range e.Consumes {
			k := p.SurfaceOf(e.Ticket, s)
			if !slices.Contains(e.WaitsForContracts, k) && !slices.Contains(e.BuildsOnBase, k) {
				out[k] = true
			}
		}
	}
	return out
}
