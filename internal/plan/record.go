package plan

import (
	"fmt"
	"slices"
	"strings"
)

// After each run afm records, for every pair of tickets the plan held
// apart, whether their changes actually overlapped, and for every pair it
// let build together that changed a common file, whether they conflicted
// and how it was resolved. The next plan of the repo learns from it: a
// hold that never paid off is not repeated, and a clash the plan missed
// becomes a hold.

// How a held pair was held: a conflict set, or a contract one uses that
// the other writes.
const (
	HoldConflict = "conflict set"
	HoldContract = "contract"
)

// How a conflict between two tickets built together was resolved.
const (
	// ClashSharedAppend is a conflict confined to files every ticket
	// appends to: resolved, and no design clash.
	ClashSharedAppend = "shared-append"
	// ClashResolved is one the later ticket's builder resolved when afm
	// brought its pull request up to date with the base.
	ClashResolved = "resolved"
	// ClashUnresolved is one the builder could not resolve: the ticket was
	// held for the operator, never merged with conflict markers.
	ClashUnresolved = "held for the operator"
)

// PairOutcome is one pair of a run's tickets, in key order, as the run
// went. Held pairs say how they were held and on what surface, and
// whether their changes overlapped: Files are the files both changed,
// shared-append files aside. Free pairs are those built together that
// changed a common file; Conflicts are the files one's base update
// conflicted in that the other changed, and Resolved how.
type PairOutcome struct {
	Run        int64    `json:"run,omitempty"`
	Tickets    []string `json:"tickets"`
	Held       bool     `json:"held"`
	Hold       string   `json:"hold,omitempty"`
	Surface    string   `json:"surface,omitempty"`
	Overlapped bool     `json:"overlapped"`
	Files      []string `json:"files,omitempty"`
	Conflicted bool     `json:"conflicted"`
	Conflicts  []string `json:"conflicts,omitempty"`
	Resolved   string   `json:"resolved,omitempty"`
	// OverClaim marks a contract hold whose consumer, named Consumer,
	// changed none of the surface's paths: the claim that it consumes the
	// surface did not hold.
	OverClaim bool   `json:"over_claim,omitempty"`
	Consumer  string `json:"consumer,omitempty"`
}

// OverClaims is how many of record's contract holds were over-claims.
func OverClaims(record []PairOutcome) int {
	n := 0
	for _, o := range record {
		if o.OverClaim {
			n++
		}
	}
	return n
}

// TicketChanges is what one ticket's build changed: the files its pull
// request changed, the files its base updates conflicted in and its
// builder resolved, and those it left in conflict.
type TicketChanges struct {
	Files      []string
	Conflicts  []string
	Unresolved []string
}

// RecordPairs is the run's record of p's pairs from what each ticket
// changed. A pair is judged only when both built a pull request.
func RecordPairs(p Plan, changes map[string]TicketChanges) []PairOutcome {
	keys := slices.Clone(p.Order)
	slices.SortFunc(keys, compareKeys)
	var out []PairOutcome
	for i, a := range keys {
		for _, b := range keys[i+1:] {
			ca, cb := changes[a], changes[b]
			if len(ca.Files) == 0 || len(cb.Files) == 0 {
				// Judged only as an over-claim, which needs the consumer's
				// files alone: its writer may never have built.
				if o, ok := p.overClaimOnly(a, b, ca, cb); ok {
					out = append(out, o)
				}
				continue
			}
			if o, ok := p.pairOutcome(a, b, ca, cb); ok {
				out = append(out, o)
			}
		}
	}
	return out
}

// overClaim is the consumer of a contract hold between a and b, and the
// surface, when the consumer's files touched none of its paths.
func (p Plan) overClaim(a, b string, ca, cb TicketChanges) (consumer, surface string, ok bool) {
	for _, c := range []struct {
		key, other string
		files      []string
	}{{a, b, ca.Files}, {b, a, cb.Files}} {
		s := p.ContractOf(c.key, c.other)
		if s != "" && len(c.files) > 0 && p.Untouched(s, c.files) {
			return c.key, s, true
		}
	}
	return "", "", false
}

// overClaimOnly is a pair not both built, recorded only when it was a
// contract hold the consumer's changes show was an over-claim.
func (p Plan) overClaimOnly(a, b string, ca, cb TicketChanges) (PairOutcome, bool) {
	consumer, s, ok := p.overClaim(a, b, ca, cb)
	if !ok {
		return PairOutcome{}, false
	}
	return PairOutcome{Tickets: []string{a, b}, Held: true, Hold: HoldContract, Surface: s, OverClaim: true, Consumer: consumer}, true
}

func (p Plan) pairOutcome(a, b string, ca, cb TicketChanges) (PairOutcome, bool) {
	o := PairOutcome{Tickets: []string{a, b}}
	o.Files = slices.DeleteFunc(common(ca.Files, cb.Files), func(f string) bool { return SharedAppendFile(p.SharedAppend, f) })
	o.Overlapped = len(o.Files) > 0
	if s, held := p.Shared(a, b); held {
		o.Held, o.Hold, o.Surface = true, HoldConflict, s
		return o, true
	}
	if s := cmpOr(p.ContractOf(a, b), p.ContractOf(b, a)); s != "" {
		o.Held, o.Hold, o.Surface = true, HoldContract, s
		if consumer, _, over := p.overClaim(a, b, ca, cb); over {
			o.OverClaim, o.Consumer = true, consumer
		}
		return o, true
	}
	conflicts := slices.Concat(common(ca.Conflicts, cb.Files), common(cb.Conflicts, ca.Files))
	unresolved := slices.Concat(common(ca.Unresolved, cb.Files), common(cb.Unresolved, ca.Files))
	all := slices.Compact(slices.Sorted(slices.Values(slices.Concat(conflicts, unresolved))))
	if len(all) == 0 && !o.Overlapped {
		return o, false
	}
	o.Conflicted, o.Conflicts = len(all) > 0, all
	switch {
	case !o.Conflicted:
	case len(unresolved) > 0:
		o.Resolved = ClashUnresolved
	case !slices.ContainsFunc(all, func(f string) bool { return !SharedAppendFile(p.SharedAppend, f) }):
		o.Resolved = ClashSharedAppend
	default:
		o.Resolved = ClashResolved
	}
	return o, true
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// common are the files in both a and b, sorted.
func common(a, b []string) []string {
	var out []string
	for _, f := range a {
		if slices.Contains(b, f) && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// DesignClash reports whether the outcome is a clash the plan missed: two
// tickets built together that conflicted outside the shared-append files.
func (o PairOutcome) DesignClash() bool {
	return !o.Held && o.Conflicted && o.Resolved != ClashSharedAppend
}

// Learn is surfaces changed by what earlier runs recorded. A design whose
// conflict-set holds never paid off, every pair held on it having changed
// no common file, holds nobody now. A surface whose files two tickets
// built together clashed in is held as a design, and a clash in a file no
// surface covers becomes a held surface of its own, so the architect
// classifies tickets against it. The surfaces passed are not changed.
func Learn(surfaces []Surface, record []PairOutcome) []Surface {
	out := slices.Clone(surfaces)
	for i, s := range out {
		out[i] = learnHold(s, record)
	}
	for _, o := range record {
		if !o.DesignClash() {
			continue
		}
		for _, f := range o.Conflicts {
			out = learnClash(out, o, f)
		}
	}
	return out
}

// learnHold drops s's hold when every pair an earlier run held apart on it
// changed no common file.
func learnHold(s Surface, record []PairOutcome) Surface {
	if !s.Exclusive() {
		return s
	}
	var held []PairOutcome
	for _, o := range record {
		if o.Held && o.Hold == HoldConflict && heldOn(o.Surface, s) {
			held = append(held, o)
		}
	}
	if len(held) == 0 || slices.ContainsFunc(held, func(o PairOutcome) bool { return o.Overlapped }) {
		return s
	}
	s.Unheld = true
	s.Learned = fmt.Sprintf("earlier runs held %d pair(s) apart on it and their changes never overlapped, so it holds nobody now", len(held))
	return s
}

// heldOn reports whether shown, a surface as a run shows it, is s.
func heldOn(shown string, s Surface) bool {
	return shown == s.Name || (s.Repo != "" && shown == s.Repo+":"+s.Name)
}

// learnClash holds every surface of out covering file, which o's tickets
// clashed in, or adds one for the file when none does; a shared-append or
// documentation surface is left alone.
func learnClash(out []Surface, o PairOutcome, file string) []Surface {
	why := fmt.Sprintf("%s clashed in %s when built together in an earlier run", joinAnd(o.Tickets), file)
	found := false
	for i, s := range out {
		if !inPaths(s.Paths, file) {
			continue
		}
		found = true
		if s.Shared() || s.Exclusive() {
			continue
		}
		out[i].Design, out[i].Unheld, out[i].Learned = true, false, why
	}
	if !found {
		out = append(out, Surface{Name: file, Paths: []string{file}, Design: true, Learned: why})
	}
	return out
}

// RecordText is a run's record as the run report shows it: the pairs held
// apart, each saying whether their changes overlapped, then the pairs
// built together that changed a common file, each saying whether they
// conflicted and how it was resolved. A record with none says nothing.
func RecordText(record []PairOutcome) string {
	if len(record) == 0 {
		return ""
	}
	var held, free strings.Builder
	for _, o := range record {
		pair := joinAnd(o.Tickets)
		if o.Held {
			overlap := "never overlapped, so the hold did not pay off"
			switch {
			case o.OverClaim:
				overlap = "over-claim, " + o.Consumer + " changed none of its paths"
			case o.Overlapped:
				overlap = "overlapped in " + strings.Join(o.Files, ", ")
			}
			fmt.Fprintf(&held, "  %s on %s: %s (%s)\n", pair, o.Surface, overlap, o.Hold)
			continue
		}
		what := "changed " + strings.Join(o.Files, ", ") + " and merged cleanly"
		if o.Conflicted {
			what = "conflicted in " + strings.Join(o.Conflicts, ", ") + ", " + o.Resolved
		}
		fmt.Fprintf(&free, "  %s: %s\n", pair, what)
	}
	var b strings.Builder
	if held.Len() > 0 {
		b.WriteString("\nHeld apart by the plan:\n" + held.String())
	}
	if free.Len() > 0 {
		b.WriteString("\nBuilt together, changing a common file:\n" + free.String())
	}
	return b.String()
}
