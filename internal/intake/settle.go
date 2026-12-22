package intake

import (
	"slices"
	"strings"
)

// Carrying is a ticket carrying a clause.
type Carrying struct {
	Clause string
	Ticket string
}

// Settled is what a delta finds there is nothing to build for. Keep moves an
// old clause's ledger entries to a new one (old id to new id), Carry records
// the tickets that already carry a new clause, and Why says, by clause id
// (the new one, or the old one of a removed clause), why it needs no work.
// Replaced is, by new clause id, the tickets whose own statement that clause
// dropped for one other tickets carry.
type Settled struct {
	Keep     map[string]string
	Carry    []Carrying
	Why      map[string]string
	Replaced map[string][]string
}

// settling is one delta being settled.
type settling struct {
	name, from, to string
	olds, news     []Clause
	carriers       map[string][]string
	out            Settled
	// dropped are the old statements of replaced clauses, to be proposed as
	// removed from their tickets.
	dropped []Clause
}

// Settle takes out of d every change there is nothing to build for: a clause
// changed only in form, one whose statement a ticket already carries
// elsewhere, and a removed one whose statement the new version still makes.
// It returns what is left to propose, and what became of the rest. carriers
// is the tickets carrying each old clause, by its id.
func Settle(name, from, to string, d Delta, carriers map[string][]string) (Delta, Settled) {
	s := &settling{name: name, from: from, to: to, olds: d.olds(), news: d.news(), carriers: carriers,
		out: Settled{Keep: map[string]string{}, Why: map[string]string{}, Replaced: map[string][]string{}}}
	rest := Delta{Unchanged: d.Unchanged}
	for _, p := range d.Changed {
		if !s.changed(p) {
			rest.Changed = append(rest.Changed, p)
		}
	}
	for _, c := range d.Added {
		if !s.covered(c, "") {
			rest.Added = append(rest.Added, c)
		}
	}
	for _, c := range d.Removed {
		if !s.removed(c) {
			rest.Removed = append(rest.Removed, c)
		}
	}
	rest.Removed = append(rest.Removed, s.dropped...)
	return rest, s.out
}

// changed says whether a changed clause is settled, recording how.
func (s *settling) changed(p Pair) bool {
	oldID, newID := ClauseID(s.name, s.from, p.Old), ClauseID(s.name, s.to, p.New)
	if SameInSubstance(p.Old, p.New) {
		s.out.Keep[oldID], s.out.Why[newID] = newID, "only its wording changed (case, spacing or punctuation)"
		return true
	}
	if !s.covered(p.New, oldID) {
		return false
	}
	s.leave(p.Old, newID)
	return true
}

// leave decides where the tickets of old go, now the clause at newID says
// what other tickets carry. They follow their statement when the new version
// still makes it, and move to newID only when they all carry that already.
// Otherwise they stay on the old clause, to have it removed.
func (s *settling) leave(old Clause, newID string) {
	oldID := ClauseID(s.name, s.from, old)
	tickets := s.carriers[oldID]
	switch {
	case len(tickets) == 0:
	case s.removed(old):
		// The reason it gives is the clause's that now states it.
		delete(s.out.Why, oldID)
	case s.allCarry(tickets, newID):
		s.out.Keep[oldID] = newID
	default:
		s.dropped = append(s.dropped, old)
		s.out.Replaced[newID] = tickets
		delete(s.out.Why, newID)
	}
}

// allCarry says whether every ticket is recorded as carrying clause id.
func (s *settling) allCarry(tickets []string, id string) bool {
	return !slices.ContainsFunc(tickets, func(t string) bool {
		return !slices.Contains(s.out.Carry, Carrying{Clause: id, Ticket: t})
	})
}

// covered records n as carried by the tickets carrying what it says under
// some other old clause than self, and says whether there are any.
func (s *settling) covered(n Clause, self string) bool {
	var tickets []string
	for _, o := range s.olds {
		id := ClauseID(s.name, s.from, o)
		if id != self && SameInSubstance(o, n) {
			tickets = append(tickets, s.carriers[id]...)
		}
	}
	if len(tickets) == 0 {
		return false
	}
	slices.Sort(tickets)
	tickets = slices.Compact(tickets)
	id := ClauseID(s.name, s.to, n)
	for _, t := range tickets {
		s.out.Carry = append(s.out.Carry, Carrying{Clause: id, Ticket: t})
	}
	s.out.Why[id] = strings.Join(tickets, ", ") + " already carries the same statement"
	return true
}

// removed says whether the new version still states a removed clause,
// recording where.
func (s *settling) removed(c Clause) bool {
	i := slices.IndexFunc(s.news, func(n Clause) bool { return SameInSubstance(c, n) })
	if i < 0 {
		return false
	}
	oldID := ClauseID(s.name, s.from, c)
	s.out.Keep[oldID] = ClauseID(s.name, s.to, s.news[i])
	s.out.Why[oldID] = "the new version still makes the same statement"
	return true
}

// olds are every clause of the old version.
func (d Delta) olds() []Clause {
	out := slices.Clone(d.Removed)
	for _, p := range slices.Concat(d.Unchanged, d.Changed) {
		out = append(out, p.Old)
	}
	return out
}

// news are every clause of the new version.
func (d Delta) news() []Clause {
	out := slices.Clone(d.Added)
	for _, p := range slices.Concat(d.Unchanged, d.Changed) {
		out = append(out, p.New)
	}
	return out
}
