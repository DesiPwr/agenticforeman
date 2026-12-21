package pack

import (
	"fmt"
	"strings"
)

// Plan is [plan]: how afm's planner holds tickets apart. SharedAppend are
// the files every ticket appends to, as globs relative to a repo's root
// (docs, an API collection, generated API files): they never hold two
// tickets apart, and a conflict confined to them is resolved without
// counting as a design clash. FoundationChain is how long a
// plan's longest chain may grow before the architect looks for shared new
// design to split out as a foundation ticket; 0 is afm's
// default.
type Plan struct {
	SharedAppend    []string
	FoundationChain int
}

// readPlan reads [plan]; no section names no shared-append files.
func readPlan(t table) (Plan, error) {
	r := reader{t: t, section: "plan"}
	if err := r.only([]string{"shared_append", "foundation_chain"}); err != nil {
		return Plan{}, err
	}
	globs := r.list("shared_append")
	chain := 0
	if _, ok := t["foundation_chain"]; ok {
		chain = r.count("foundation_chain")
	}
	if r.err != nil {
		return Plan{}, r.err
	}
	if _, ok := t["foundation_chain"]; ok && chain < 2 {
		return Plan{}, fmt.Errorf("[plan] foundation_chain must be 2 or more: a chain of one ticket has nothing to split")
	}
	for _, g := range globs {
		switch {
		case strings.TrimSpace(g) == "":
			return Plan{}, fmt.Errorf("[plan] shared_append has a blank entry")
		case strings.HasPrefix(g, "/"):
			return Plan{}, fmt.Errorf("[plan] shared_append %q: a glob is relative to the repo's root", g)
		}
	}
	return Plan{SharedAppend: globs, FoundationChain: chain}, nil
}
