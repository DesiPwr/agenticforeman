package pack

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Decisions is [decisions]: which kinds of decision a run files in the
// tracker as question tickets. InTracker lists them; nil keeps afm's
// default, none: every decision goes to the operator's inbox first, as the
// operator answers most of them (one run filed three product questions the
// operator then answered). A decision naming the requirement it would change,
// that only the product owner can decide, is filed whatever this says, and
// a person may ask any other in the tracker.
type Decisions struct {
	InTracker []string
}

// InTrackerAll is the in_tracker value that files every kind.
const InTrackerAll = "all"

// TrackerKinds are the kinds a run files in the tracker; nil files none.
func (d Decisions) TrackerKinds() []string {
	return d.InTracker
}

// readDecisions reads [decisions]. in_tracker is a list of kinds, or "all"
// on its own or as the list's one item.
func readDecisions(t table) (Decisions, error) {
	r := reader{t: t, section: "decisions"}
	if err := r.only([]string{"in_tracker"}); err != nil {
		return Decisions{}, err
	}
	v, ok := t["in_tracker"]
	if !ok {
		return Decisions{}, nil
	}
	kinds := store.PersonDecisionKinds()
	usage := fmt.Errorf("[decisions] in_tracker must be %q or a list of %s", InTrackerAll, strings.Join(kinds, ", "))
	switch {
	case !v.isList && v.str == InTrackerAll, v.isList && slices.Equal(v.list, []string{InTrackerAll}):
		return Decisions{InTracker: kinds}, nil
	case !v.isList:
		return Decisions{}, usage
	}
	for _, k := range v.list {
		if !slices.Contains(kinds, k) {
			return Decisions{}, fmt.Errorf("%w, not %q", usage, k)
		}
	}
	return Decisions{InTracker: v.list}, nil
}
