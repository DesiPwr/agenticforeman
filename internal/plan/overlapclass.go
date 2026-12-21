package plan

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Who classed an overlap the rule could not class.
const (
	OverlapByOperator = "operator"
	OverlapByPlanner  = "planner"
)

// How the planner says a ticket touches a surface it shares, asked of a
// plan approved before afm recorded whether a ticket only adds to a
// surface or defines it.
const (
	TouchAddsTo  = "adds"
	TouchDefines = "defines"
	TouchUnsure  = "unsure"
)

// WithOverlap is the plan with o's class recorded on the overlap of o's two
// tickets on o's surface, replacing what was there; the plan it is made
// from is left as it was. A defining class names o's first ticket its
// definer. A pair the plan does not have on that surface, a class that is
// neither defining nor additive, and one with no why are refused.
func (p Plan) WithOverlap(o Overlap) (Plan, error) {
	if len(o.Tickets) != 2 || o.Tickets[0] == o.Tickets[1] {
		return p, errors.New("an overlap is classed for two tickets")
	}
	if o.Class != OverlapAdditive && o.Class != OverlapDefining {
		return p, fmt.Errorf("class %q is neither %s nor %s", o.Class, OverlapAdditive, OverlapDefining)
	}
	if o.Why = strings.TrimSpace(o.Why); o.Why == "" {
		return p, errors.New("say why the overlap is classed so")
	}
	a, b := o.Tickets[0], o.Tickets[1]
	i := slices.IndexFunc(p.Overlaps, func(x Overlap) bool {
		return x.Surface == o.Surface && slices.Contains(x.Tickets, a) && slices.Contains(x.Tickets, b)
	})
	if i < 0 {
		return p, fmt.Errorf("the plan has no overlap of %s and %s on %s; afm status lists its overlaps", a, b, o.Surface)
	}
	o.Definer = ""
	if o.Class == OverlapDefining {
		o.Definer = a
	}
	o.Tickets = slices.Clone(p.Overlaps[i].Tickets)
	p.Overlaps = slices.Clone(p.Overlaps)
	p.Overlaps[i] = o
	return p, nil
}

// ReclassedAdditive reports whether the operator or the planner classed a
// and b's overlap on surface additive, where the rule could not. Only such
// a pair holds a surface allowing one holder side by side: a pair the rule
// classes additive is on a surface the store already lets several hold.
func (p Plan) ReclassedAdditive(a, b, surface string) bool {
	return p.Additive(a, b, surface) && slices.ContainsFunc(p.Overlaps, func(o Overlap) bool {
		return o.Source != "" && o.Surface == surface && slices.Contains(o.Tickets, a) && slices.Contains(o.Tickets, b)
	})
}

// Decider answers a question with a choice for each thing it asks.
// *Architect is one.
type Decider interface {
	Decide(ctx context.Context, q Question) (Answer, error)
}

// AskOverlaps asks d, once per plan, how the tickets of each pair the rule
// left unclassed touch their surface: whether each only adds to it or
// defines it. Only pairs with a ticket not yet started (started says which
// did) are asked of; both tickets of such a pair are. A pair both answers
// decide is classed as the rule would class it, with the planner as its
// source, a ticket it is unsure of counting as only adding; two
// that define stay held as before. It reports whether it
// classed any. A failed question leaves the plan as it was, to be asked
// again.
func (p *Plan) AskOverlaps(ctx context.Context, d Decider, started func(string) bool) (bool, error) {
	if p.OverlapsAsked {
		return false, nil
	}
	asks := p.undecided(started)
	if len(asks) == 0 {
		return false, nil
	}
	classed := slices.Clone(p.Overlaps)
	changed := false
	for _, surface := range slices.Sorted(maps.Keys(asks)) {
		ans, err := d.Decide(ctx, p.touchQuestion(surface, asks[surface]))
		if err != nil {
			return false, fmt.Errorf("ask the planner how tickets touch %s: %w", surface, err)
		}
		for i, o := range classed {
			if o.Surface != surface || o.Class != "" {
				continue
			}
			if got, ok := fromAnswers(o, ans); ok {
				classed[i], changed = got, true
			}
		}
	}
	p.Overlaps, p.OverlapsAsked = classed, true
	return changed, nil
}

// undecided are the tickets to ask about, by surface: both of each
// unclassed pair with a ticket not yet started.
func (p Plan) undecided(started func(string) bool) map[string][]string {
	out := map[string][]string{}
	for _, o := range p.Overlaps {
		if o.Class != "" || len(o.Tickets) != 2 {
			continue
		}
		if started != nil && started(o.Tickets[0]) && started(o.Tickets[1]) {
			continue
		}
		for _, k := range o.Tickets {
			if !slices.Contains(out[o.Surface], k) {
				out[o.Surface] = append(out[o.Surface], k)
			}
		}
	}
	for s := range out {
		slices.SortFunc(out[s], compareKeys)
	}
	return out
}

func (p Plan) touchQuestion(surface string, keys []string) Question {
	var ctx strings.Builder
	q := Question{
		Text: fmt.Sprintf("This run's plan was approved before afm recorded whether a ticket only adds to a surface or defines it, "+
			"so the tickets below are held apart on %s. For each, say whether it only adds to %s (%s: new files or entries beside "+
			"what is there, such as a new dialog, which another ticket adding beside it does not change), defines it (%s: it changes "+
			"the surface's design or the contract others use, shown by the files it will change), or %s when its ticket does not say. "+
			"A ticket answered %s holds no other back: both build at once, and the second to merge is brought up to date with the base.",
			surface, surface, TouchAddsTo, TouchDefines, TouchUnsure, TouchUnsure),
		Tickets: keys,
	}
	for _, k := range keys {
		q.Choices = append(q.Choices, Choice{Name: k, Options: []string{TouchAddsTo, TouchDefines, TouchUnsure}})
		if e, ok := p.Ticket(k); ok {
			fmt.Fprintf(&ctx, "%s: %s\n", k, e.Title)
		}
	}
	q.Context = ctx.String()
	return q
}

// fromAnswers classes o from the planner's answers for its two tickets, as
// the rule classes a pair: two that only add are additive, one adding
// beside one defining is defining, and two that define stay unclassed. An
// answer unsure, or none, is not shown to change the surface: that ticket
// only adds, so it holds nobody back there.
func fromAnswers(o Overlap, ans Answer) (Overlap, bool) {
	var ts []touch
	for _, k := range o.Tickets {
		switch ans.Choices[k] {
		case TouchAddsTo:
			ts = append(ts, touch{key: k, how: touchAdds})
		case TouchDefines:
			ts = append(ts, touch{key: k, how: touchDefines})
		default:
			ts = append(ts, touch{key: k, how: touchAdds, guessed: true})
		}
	}
	got, ok := classPair(o.Surface, ts[0], ts[1], holdOn{held: true, thing: o.Surface})
	if !ok || got.Class == "" {
		return o, false
	}
	got.Source = OverlapByPlanner
	if r := strings.TrimSpace(ans.Reason); r != "" {
		got.Why = "the planner says: " + r + "; " + got.Why
	}
	return got, true
}

// classedBy is who classed o, as afm status says it before its why; empty
// for a pair afm's rule classed.
func classedBy(o Overlap) string {
	switch o.Source {
	case OverlapByOperator:
		if o.By != "" {
			return "classed by the operator " + o.By + ": "
		}
		return "classed by the operator: "
	case OverlapByPlanner:
		return "classed by the planner: "
	}
	return ""
}
