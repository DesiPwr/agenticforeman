package plan

import (
	"slices"
	"strings"
)

// One dependency was once read three ways: the start check let a consumer
// build beside its contract's writer, the inbox listed it ready to merge,
// and afm merge refused it for the writer's contract. ContractWaits is now the one rule all three
// read, so a ticket listed ready can merge.

// ContractWait is a ticket's wait on the contract Producer writes on
// Surface, as the plan graph names the surface.
type ContractWait struct {
	Producer string
	Surface  string
}

// ContractWaits are the contracts key waits on, surface by surface in the
// order it consumes them: each other planned ticket producing a surface it
// consumes. Not waited on are a surface tickets only add to, a producer
// only guessed to change it, one they overlap additively on, one an
// operator released key from, one that joined while key's pull request
// was open, and one that joined the run after key, which key's
// plan never gave it as a producer. The start check, the inbox and Home,
// and afm merge read this alone.
func (p Plan) ContractWaits(key string) []ContractWait {
	return p.contractWaits(key, false)
}

// contractWaits is ContractWaits, with operator releases kept when
// withReleased says so, to name what a release released.
func (p Plan) contractWaits(key string, withReleased bool) []ContractWait {
	e, ok := p.Ticket(key)
	if !ok {
		return nil
	}
	keys := newSurfaceKeys(p.Surfaces, p.tickets())
	shared := keys.shared()
	var out []ContractWait
	for _, c := range e.Consumes {
		want := keys.of(e.Ticket, c)
		if shared[want] {
			continue
		}
		for _, o := range p.Tickets {
			if !p.writesContract(keys, o, want) || !p.holds(e, o, want, withReleased) {
				continue
			}
			w := ContractWait{Producer: o.Key, Surface: want}
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// writesContract reports whether o produces the surface keyed want, more
// than a guess.
func (p Plan) writesContract(keys surfaceKeys, o Entry, want string) bool {
	return slices.ContainsFunc(o.Produces, func(s string) bool {
		k := keys.of(o.Ticket, s)
		return k == want && !keys.guessed(o.Ticket, s, k)
	})
}

// holds reports whether producer o holds consumer e on surface.
func (p Plan) holds(e, o Entry, surface string, withReleased bool) bool {
	switch {
	case o.Key == e.Key,
		slices.Contains(o.JoinedAfter, e.Key),
		joinedLater(o.Ticket, e.Ticket),
		p.Additive(e.Key, o.Key, surface),
		!withReleased && p.ContractReleased(e.Key, o.Key):
		return false
	}
	return true
}

// HoldsContract is ContractWaits for one producer of one surface, as the
// run shows the surface (repo:name, or the name alone): whether consumer
// waits on producer's contract there, and decided, whether the plan knows
// the pair at all. It does when both are planned and the plan gives
// producer the surface, or producer joined the run after consumer, which
// the plan never gave it as a producer however the run recorded it. Where
// it does not, the caller judges by what the run recorded.
func (p Plan) HoldsContract(consumer, producer, surface string) (holds, decided bool) {
	e, ok := p.Ticket(consumer)
	o, found := p.Ticket(producer)
	if !ok || !found {
		return false, false
	}
	keys := newSurfaceKeys(p.Surfaces, p.tickets())
	gives := slices.ContainsFunc(o.Produces, func(s string) bool { return shownAs(keys.of(o.Ticket, s), surface) })
	if !gives && !joinedLater(o.Ticket, e.Ticket) {
		return false, false
	}
	holds = slices.ContainsFunc(p.ContractWaits(consumer), func(w ContractWait) bool {
		return w.Producer == producer && shownAs(w.Surface, surface)
	})
	return holds, true
}

// shownAs reports whether the plan graph's key for a surface is the one a
// run shows: equal, or the same name where one leaves out the repo.
func shownAs(key, shown string) bool {
	if key == shown {
		return true
	}
	kRepo, kName, kHas := strings.Cut(key, ":")
	sRepo, sName, sHas := strings.Cut(shown, ":")
	switch {
	case kHas && !sHas:
		return kName == shown && kRepo != ""
	case sHas && !kHas:
		return sName == key && sRepo != ""
	}
	return false
}

// joinedLater reports whether producer joined the run after consumer was
// planned or joined: the plan consumer was built to never had it.
func joinedLater(producer, consumer Ticket) bool {
	return producer.Joined > 0 && (consumer.Joined == 0 || consumer.Joined < producer.Joined)
}

// tickets are the plan's tickets as the architect classified them.
func (p Plan) tickets() []Ticket {
	out := make([]Ticket, len(p.Tickets))
	for i, e := range p.Tickets {
		out[i] = e.Ticket
	}
	return out
}

// nextJoin is the number the next ticket to join the run takes: one more
// than any that joined before it.
func nextJoin(p Plan) int {
	n := 0
	for _, e := range p.Tickets {
		n = max(n, e.Joined)
	}
	return n + 1
}
