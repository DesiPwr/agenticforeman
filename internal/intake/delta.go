package intake

import (
	"slices"
	"strings"
	"unicode"
)

// Delta is how a new version of a document differs from an old one, clause
// by clause, each list in the order of the document it comes from.
type Delta struct {
	Unchanged []Pair
	Changed   []Pair
	Added     []Clause
	Removed   []Clause
}

// Pair is a clause in the old version and the one it became.
type Pair struct {
	Old, New Clause
}

// Diff compares two versions requirement by requirement. Within one, a
// clause with the same label and words is unchanged wherever it moved, so
// a sentence put in front does not make every later one look reworded. The
// clauses left over pair in order with an old one of the same label, plain
// sentences with plain ones, as changed; any still left are added or
// removed. Each list keeps its document's order. Footnotes take no part.
func Diff(old, upd []Clause) Delta {
	var d Delta
	old, upd = requirementClauses(old), requirementClauses(upd)
	olds, news := byRequirement(old), byRequirement(upd)
	used := map[*Clause]bool{}
	same := func(o, n *Clause) bool { return o.Label == n.Label && o.Text == n.Text }
	sameLabel := func(o, n *Clause) bool { return o.Label == n.Label }
	for _, req := range requirements(upd) {
		var left []*Clause
		for _, n := range news[req] {
			if o := firstUnused(olds[req], n, same, used); o != nil {
				d.Unchanged = append(d.Unchanged, Pair{Old: *o, New: *n})
				continue
			}
			left = append(left, n)
		}
		for _, n := range left {
			if o := firstUnused(olds[req], n, sameLabel, used); o != nil {
				d.Changed = append(d.Changed, Pair{Old: *o, New: *n})
				continue
			}
			d.Added = append(d.Added, *n)
		}
	}
	for i := range old {
		if !used[&old[i]] {
			d.Removed = append(d.Removed, old[i])
		}
	}
	return d
}

// SameInSubstance says whether two clauses say the same thing: the same
// label, and the same words, numbers and meaning-bearing symbols once case,
// spacing and punctuation are ignored.
func SameInSubstance(o, n Clause) bool {
	return o.Label == n.Label && slices.Equal(substance(o.Text), substance(n.Text))
}

// substance is text's words, numbers and the symbols that change what it
// says, lower-cased, in order.
func substance(text string) []string {
	rs := []rune(strings.Map(oneDash, strings.ToLower(text)))
	var out []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for i, r := range rs {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(r)
			continue
		}
		flush()
		if bearsMeaning(rs, i) {
			out = append(out, string(r))
		}
	}
	flush()
	return out
}

// oneDash writes every dash and the minus sign as a hyphen, so which was
// typed makes no difference.
func oneDash(r rune) rune {
	if r == '−' || unicode.Is(unicode.Pd, r) {
		return '-'
	}
	return r
}

// bearsMeaning says whether the symbol at i changes what the text says:
// comparison and maths signs, currency and percent wherever they are, and
// punctuation only where it works on a number. Anything in doubt counts,
// which asks a person rather than dropping a change.
func bearsMeaning(rs []rune, i int) bool {
	switch r := rs[i]; r {
	case '%', '‰':
		return true
	case '!':
		return at(rs, i+1) == '='
	case '-':
		sign := isAmount(at(rs, i+1)) && !unicode.IsLetter(at(rs, i-1))
		return sign || betweenNumbers(rs, i)
	case '*', '/':
		return betweenNumbers(rs, i)
	case '.', ',', ':':
		return unicode.IsDigit(at(rs, i-1)) && unicode.IsDigit(at(rs, i+1))
	default:
		return unicode.In(r, unicode.Sm, unicode.Sc)
	}
}

// isAmount says whether r starts a number or a sum of money.
func isAmount(r rune) bool { return unicode.IsDigit(r) || unicode.Is(unicode.Sc, r) }

// betweenNumbers says whether digits stand either side of i, spaces aside.
func betweenNumbers(rs []rune, i int) bool {
	before, after := i-1, i+1
	for unicode.IsSpace(at(rs, before)) {
		before--
	}
	for unicode.IsSpace(at(rs, after)) {
		after++
	}
	return unicode.IsDigit(at(rs, before)) && unicode.IsDigit(at(rs, after))
}

// at is the rune at i, or 0 outside the text.
func at(rs []rune, i int) rune {
	if i < 0 || i >= len(rs) {
		return 0
	}
	return rs[i]
}

// firstUnused is the first old clause not used yet that matches n, marked
// used, or nil when none does.
func firstUnused(olds []*Clause, n *Clause, match func(o, n *Clause) bool, used map[*Clause]bool) *Clause {
	for _, o := range olds {
		if !used[o] && match(o, n) {
			used[o] = true
			return o
		}
	}
	return nil
}

func byRequirement(cs []Clause) map[string][]*Clause {
	out := map[string][]*Clause{}
	for i := range cs {
		out[cs[i].Requirement] = append(out[cs[i].Requirement], &cs[i])
	}
	return out
}

// requirements are the requirement numbers in cs, each once, in order.
func requirements(cs []Clause) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cs {
		if !seen[c.Requirement] {
			seen[c.Requirement] = true
			out = append(out, c.Requirement)
		}
	}
	return out
}

// Kinds of proposal.
const (
	// ProposeEdit rewords a criterion of a ticket that carries a changed clause.
	ProposeEdit = "edit"
	// ProposeTicket is a new ticket for a clause no ticket carries.
	ProposeTicket = "ticket"
	// ProposeRemove drops a criterion of a ticket carrying a removed clause.
	ProposeRemove = "remove"
)

// Proposal is one change the delta asks a person to approve. OldClause and
// OldText are empty for an added clause, NewClause and NewText for a
// removed one, and Ticket for a new ticket.
type Proposal struct {
	Kind      string
	Ticket    string
	OldClause string
	NewClause string
	OldText   string
	NewText   string
}

// Draft proposes, for only the changed, added and removed clauses, an edit
// to each ticket carrying a changed clause, a new ticket for a clause no
// ticket carries, and a removal from each ticket carrying a removed clause.
// carriers is the tickets carrying each old clause, by its id. Unchanged
// clauses propose nothing: their tickets keep them.
func Draft(name, from, to string, d Delta, carriers map[string][]string) []Proposal {
	var out []Proposal
	for _, p := range d.Changed {
		oldID, newID := ClauseID(name, from, p.Old), ClauseID(name, to, p.New)
		tickets := carriers[oldID]
		if len(tickets) == 0 {
			out = append(out, Proposal{Kind: ProposeTicket, OldClause: oldID, NewClause: newID, OldText: Wording(p.Old), NewText: Wording(p.New)})
		}
		for _, t := range tickets {
			out = append(out, Proposal{Kind: ProposeEdit, Ticket: t, OldClause: oldID, NewClause: newID, OldText: Wording(p.Old), NewText: Wording(p.New)})
		}
	}
	for _, c := range d.Added {
		out = append(out, Proposal{Kind: ProposeTicket, NewClause: ClauseID(name, to, c), NewText: Wording(c)})
	}
	for _, c := range d.Removed {
		id := ClauseID(name, from, c)
		for _, t := range carriers[id] {
			out = append(out, Proposal{Kind: ProposeRemove, Ticket: t, OldClause: id, OldText: Wording(c)})
		}
	}
	return out
}

// Wording is a clause as a criterion reads it: its words, after its label
// when it has one.
func Wording(c Clause) string {
	if c.Label == "" {
		return c.Text
	}
	return c.Label + ": " + c.Text
}
