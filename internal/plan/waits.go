package plan

import (
	"fmt"
	"slices"
	"strings"
)

// Waits is each thing key waits for, in plain words a person reads on the
// plan page: which ticket, which surface, and whether it is a contract, a
// blocker or a conflict set. A ticket not planned waits for nothing here.
func (p Plan) Waits(key string) []string {
	e, ok := p.Ticket(key)
	if !ok {
		return nil
	}
	var out []string
	for _, s := range e.WaitsForContracts {
		out = append(out, fmt.Sprintf("Waits for the %s contract, which %s writes (a contract)", s, strings.Join(p.writers(e, s), " or ")))
	}
	for _, k := range e.WaitsForTickets {
		why := k + " blocks it in the tracker"
		if slices.Contains(e.BuildsOn, k) {
			why = "it builds on " + k + "'s code"
		}
		out = append(out, fmt.Sprintf("Waits for %s to merge: %s (a blocker)", k, why))
	}
	for _, k := range e.ClosedBlockers {
		out = append(out, fmt.Sprintf("Does not wait for %s: it was closed in the tracker without its work done, so it was resolved without merging", k))
	}
	for _, cs := range p.ConflictSets {
		if !slices.Contains(cs.Tickets, key) {
			continue
		}
		others := slices.DeleteFunc(slices.Clone(cs.Tickets), func(k string) bool { return k == key || p.Additive(key, k, cs.Shown()) })
		if len(others) == 0 {
			continue
		}
		line := fmt.Sprintf("Never builds at the same time as %s: they share the surface %s (a conflict set)", strings.Join(others, ", "), cs.Shown())
		if cs.Why != "" {
			line = fmt.Sprintf("Never builds at the same time as %s: %s (a conflict set)", strings.Join(others, ", "), cs.Why)
		}
		out = append(out, line)
	}
	return out
}

// writers are the other planned tickets that produce the surface e waits
// for the contract of, as the plan graph keys it.
func (p Plan) writers(e Entry, surface string) []string {
	var out []string
	for _, o := range p.Tickets {
		if o.Key == e.Key {
			continue
		}
		if slices.ContainsFunc(o.Produces, func(s string) bool { return p.SurfaceOf(o.Ticket, s) == surface }) {
			out = append(out, o.Key)
		}
	}
	return out
}
