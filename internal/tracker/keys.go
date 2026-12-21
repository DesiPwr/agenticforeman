package tracker

import "fmt"

// ReasonUnreadable is why a picked ticket the tracker cannot read is left out.
const ReasonUnreadable = "the tracker cannot read it"

// ClassifyKeys sorts the picked keys as Classify does, in the order they
// were picked, once each. cs are the tickets the tracker read for them,
// with their status. A key with no ticket in cs, or whose ticket is not in
// state, is left out with why; candidates nobody picked are ignored.
func ClassifyKeys(keys []string, state string, cs []Candidate) ReadySet {
	byKey := make(map[string]Candidate, len(cs))
	for _, c := range cs {
		byKey[c.Key] = c
	}
	var picked []Candidate
	var left []Held
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		c, ok := byKey[k]
		switch {
		case !ok:
			left = append(left, Held{Ticket: Ticket{Key: k}, Reason: ReasonUnreadable})
		case c.Status != state:
			left = append(left, Held{Ticket: c.Ticket, Reason: fmt.Sprintf("it is in %q, not %q", c.Status, state)})
		default:
			picked = append(picked, c)
		}
	}
	set := Classify(picked)
	set.LeftOut = left
	return set
}
