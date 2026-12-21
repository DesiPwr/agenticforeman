package tracker

import (
	"maps"
	"slices"
)

// Without is the set with each blocker link drop names left out, as when
// afm wrote the link itself for a wait that is not on the blocker merging
// . A ticket left with no unfinished blocker is listed ready,
// after those ready already. The set it is made from is left as it was.
func (s ReadySet) Without(drop func(blocker, key string) bool) ReadySet {
	keep := func(key string, by []string) []string {
		return slices.DeleteFunc(slices.Clone(by), func(b string) bool { return drop(b, key) })
	}
	out := s
	out.Ready = slices.Clone(s.Ready)
	out.Blocked = nil
	for _, b := range s.Blocked {
		if b.By = keep(b.Key, b.By); len(b.By) == 0 {
			out.Ready = append(out.Ready, b.Ticket)
			continue
		}
		out.Blocked = append(out.Blocked, b)
	}
	if s.Linked != nil {
		out.Linked = maps.Clone(s.Linked)
		for key, by := range out.Linked {
			out.Linked[key] = keep(key, by)
		}
	}
	return out
}
