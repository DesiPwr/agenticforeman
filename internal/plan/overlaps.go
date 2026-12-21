package plan

import (
	"fmt"
	"slices"
	"strings"
)

// How two tickets touching one shared surface overlap. A defining
// overlap is one ticket writing the contract the other uses: the definer
// goes first and its contract is frozen. An additive overlap is two tickets
// that only add to the surface's files: neither holds the other, both build
// from the base at once, and the one that merges second is brought up to
// date with the base, its builder resolving any conflict, before it merges.
const (
	OverlapDefining = "defining"
	OverlapAdditive = "additive"
)

// Overlap is two planned tickets on one surface, at least one changing it.
// Class is empty for a pair afm cannot class, which is held as before
// overlaps were classed. Definer is the ticket a defining overlap waits for.
// Source is who classed it when not afm's rule: the operator (By names
// them) or the planner asked on continue.
type Overlap struct {
	Surface string   `json:"surface"`
	Tickets []string `json:"tickets"`
	Class   string   `json:"class,omitempty"`
	Definer string   `json:"definer,omitempty"`
	Why     string   `json:"why"`
	Source  string   `json:"source,omitempty"`
	By      string   `json:"by,omitempty"`
}

// How a ticket touches a surface, read from its plan: it defines a surface
// it produces whose design is held alone, only adds to one it produces that
// allows several holders (additive, or documentation), and uses one it
// consumes.
const (
	touchUses = iota
	touchAdds
	touchDefines
)

// guessed marks a touch counted as only adding because nothing showed the
// ticket changes the surface, which the rule would otherwise hold alone.
type touch struct {
	key     string
	how     int
	guessed bool
}

// classOverlaps classes every overlap among tickets, in surface and then
// key order. A pair where one joined the run while the other's pull request
// was open is left out: neither waits on the other already.
func classOverlaps(surfaces []Surface, tickets []Ticket) []Overlap {
	joined := map[string][]string{}
	for _, t := range tickets {
		joined[t.Key] = t.JoinedAfter
	}
	apart := func(a, b string) bool {
		return a == b || slices.Contains(joined[a], b) || slices.Contains(joined[b], a)
	}
	keys := newSurfaceKeys(surfaces, tickets)
	var out []Overlap
	for k, ts := range touches(surfaces, tickets) {
		slices.SortFunc(ts, func(a, b touch) int { return compareKeys(a.key, b.key) })
		hold := holdOn{thing: k}
		if s, ok := keys.design(k); ok {
			hold = holdOn{held: true, thing: designThing(s, k)}
		}
		for i, a := range ts {
			for _, b := range ts[i+1:] {
				if o, ok := classPair(k, a, b, hold); ok && !apart(a.key, b.key) {
					out = append(out, o)
				}
			}
		}
	}
	sortOverlaps(out)
	return out
}

// touches are how each ticket touches each surface, by the plan graph's key.
func touches(surfaces []Surface, tickets []Ticket) map[string][]touch {
	keys := newSurfaceKeys(surfaces, tickets)
	shared := keys.shared()
	on := map[string][]touch{}
	for _, t := range tickets {
		for _, s := range t.Produces {
			k := keys.of(t, s)
			tc := touch{key: t.Key, how: touchDefines}
			switch {
			case shared[k]:
				tc.how = touchAdds
			case keys.guessed(t, s, k):
				tc.how, tc.guessed = touchAdds, true
			}
			on[k] = append(on[k], tc)
		}
		for _, s := range t.Consumes {
			if !slices.Contains(t.Produces, s) {
				k := keys.of(t, s)
				on[k] = append(on[k], touch{key: t.Key, how: touchUses})
			}
		}
	}
	return on
}

func sortOverlaps(out []Overlap) {
	slices.SortFunc(out, func(a, b Overlap) int {
		if c := strings.Compare(a.Surface, b.Surface); c != 0 {
			return c
		}
		if c := compareKeys(a.Tickets[0], b.Tickets[0]); c != 0 {
			return c
		}
		return compareKeys(a.Tickets[1], b.Tickets[1])
	})
}

// holdOn is how a surface holds the tickets that change it: held when it
// is a design they rely on, and thing, what they change there as
// a hold names it.
type holdOn struct {
	held  bool
	thing string
}

// classPair classes a and b, in key order, on surface k, which holds as
// hold says; two that only use it do not overlap.
func classPair(k string, a, b touch, hold holdOn) (Overlap, bool) {
	o := Overlap{Surface: k, Tickets: []string{a.key, b.key}}
	const settle = ": both build from the base at once, and the one that merges second is brought up to date with the base, " +
		"its builder resolving any conflict, before it merges"
	switch {
	case a.how == touchUses && b.how == touchUses:
		return Overlap{}, false
	case a.guessed || b.guessed:
		// The planner, not the surface, lets them share it: the store holds
		// such a surface alone unless the pair's class says otherwise. A
		// definer beside a guess builds at once too, as a conflict set holds
		// either back behind the other.
		o.Class, o.Source, o.Why = OverlapAdditive, OverlapByPlanner, guessWhy(k, a, b)+settle
	case a.how == touchDefines && b.how == touchDefines && !hold.held:
		// Sharing a surface alone holds nobody apart.
		o.Class = OverlapAdditive
		o.Why = fmt.Sprintf("both change files of %s, but it is no contract, schema or migration order either relies on", k) + settle
	case a.how == touchDefines && b.how == touchDefines:
		o.Why = fmt.Sprintf("both change %s, which each relies on as the other leaves it: they never build at once", hold.thing)
	case a.how == touchDefines || b.how == touchDefines:
		def, user := a.key, b.key
		if b.how == touchDefines {
			def, user = b.key, a.key
		}
		o.Class, o.Definer = OverlapDefining, def
		o.Why = fmt.Sprintf("%s changes %s, which %s relies on: %s goes first and its contract is frozen before %s builds against it", def, hold.thing, user, def, user)
	case a.how == touchAdds && b.how == touchAdds:
		o.Class = OverlapAdditive
		o.Why = fmt.Sprintf("both only add to %s", k) + settle
	default:
		adder, user := a.key, b.key
		if b.how == touchAdds {
			adder, user = b.key, a.key
		}
		o.Class = OverlapAdditive
		o.Why = fmt.Sprintf("%s only adds to %s, which %s uses as it is on the base", adder, k, user) + settle
	}
	return o, true
}

// guessWhy says which of a and b only guessed they change surface k.
func guessWhy(k string, a, b touch) string {
	switch {
	case a.guessed && b.guessed:
		return fmt.Sprintf("%s and %s are not shown to change %s from the code they will touch, so neither holds the other back", a.key, b.key, k)
	case a.guessed:
		return fmt.Sprintf("%s is not shown to change %s from the code it will touch, so it holds %s back on nothing", a.key, k, b.key)
	}
	return fmt.Sprintf("%s is not shown to change %s from the code it will touch, so it holds %s back on nothing", b.key, k, a.key)
}

// ClassOverlaps classes the overlaps of a plan approved before they were
// classed, from what each ticket's plan says it defines or only adds to,
// and reports whether it did; a plan already classed is left as it is.
func (p *Plan) ClassOverlaps() bool {
	if p.OverlapsClassed {
		return false
	}
	tickets := make([]Ticket, len(p.Tickets))
	for i, e := range p.Tickets {
		tickets[i] = e.Ticket
	}
	p.Overlaps, p.OverlapsClassed = classOverlaps(p.Surfaces, tickets), true
	return true
}

// Additive reports whether the plan classes a and b's overlap on surface,
// as the plan graph keys it, additive: neither waits for the other there.
// An unclassed plan has no additive overlap, so its tickets wait as before.
func (p Plan) Additive(a, b, surface string) bool {
	return slices.ContainsFunc(p.Overlaps, func(o Overlap) bool {
		return o.Class == OverlapAdditive && o.Surface == surface && slices.Contains(o.Tickets, a) && slices.Contains(o.Tickets, b) && a != b
	})
}

// OverlapsText is the plan's overlaps as afm plan --show and afm status
// list them: each pair's class and why. A plan with none says nothing.
func OverlapsText(p Plan) string {
	if !p.OverlapsClassed {
		if len(p.Tickets) < 2 {
			return ""
		}
		return "\nOverlaps: not classed yet; afm classes them when the run next starts or continues.\n"
	}
	if len(p.Overlaps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nOverlaps (tickets sharing a surface):\n")
	for _, o := range p.Overlaps {
		fmt.Fprintf(&b, "  %s and %s on %s: %s (%s%s)\n", o.Tickets[0], o.Tickets[1], o.Surface, classOr(o.Class), classedBy(o), o.Why)
	}
	return b.String()
}

func classOr(class string) string {
	if class == "" {
		return "not classed, held as before"
	}
	return class
}
