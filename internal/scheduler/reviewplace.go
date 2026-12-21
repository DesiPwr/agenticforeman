package scheduler

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ReviewCandidate is a machine the review gate of a ticket could run on:
// its free slots and the MCP connectors it has.
type ReviewCandidate struct {
	Machine    string
	FreeSlots  int
	Connectors []string
}

// ErrNoReviewMachine means no machine can run a ticket's review gate.
var ErrNoReviewMachine = errors.New("no machine can run the review")

// PlaceReview chooses the machine a ticket's review gate runs on. The
// machine that built it runs it when it holds every connector the review
// needs: its worktree and builder are there, and its build slot passes to
// the gate. Otherwise the review goes to the machine with those
// connectors and the most free slots, ties by name.
func PlaceReview(builder string, need []string, cands []ReviewCandidate) (Place, error) {
	var out []string
	var lacks []string
	for _, c := range cands {
		if c.Machine != builder {
			continue
		}
		if lacks = missing(need, c.Connectors); len(lacks) == 0 {
			return Place{Machine: builder, Why: builder + " built the ticket and has what its review needs, so it reviews it"}, nil
		}
		out = append(out, fmt.Sprintf("%s lacks %s", builder, strings.Join(lacks, ", ")))
	}
	var fit []ReviewCandidate
	for _, c := range cands {
		switch {
		case c.Machine == builder:
		case len(missing(need, c.Connectors)) > 0:
			out = append(out, fmt.Sprintf("%s lacks %s", c.Machine, strings.Join(missing(need, c.Connectors), ", ")))
		case c.FreeSlots <= 0:
			out = append(out, c.Machine+" has no free slot")
		default:
			fit = append(fit, c)
		}
	}
	if len(fit) == 0 {
		if len(out) == 0 {
			out = append(out, "no machine is online")
		}
		return Place{}, fmt.Errorf("%w: %s", ErrNoReviewMachine, strings.Join(out, "; "))
	}
	slices.SortFunc(fit, func(a, b ReviewCandidate) int {
		return cmp.Or(cmp.Compare(b.FreeSlots, a.FreeSlots), strings.Compare(a.Machine, b.Machine))
	})
	why := fmt.Sprintf("%s has what the review needs and %d free slots", fit[0].Machine, fit[0].FreeSlots)
	if len(out) > 0 {
		why += ", while " + strings.Join(out, "; ")
	}
	return Place{Machine: fit[0].Machine, Why: why}, nil
}

// missing are the connectors in need that have lacks.
func missing(need, have []string) []string {
	var out []string
	for _, n := range need {
		if !slices.Contains(have, n) {
			out = append(out, n)
		}
	}
	return out
}
