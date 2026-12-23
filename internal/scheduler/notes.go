package scheduler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket's comments are for the people who read it: something they must
// do, or a change to the ticket. How afm runs (a stall, a hold, a decision
// about either) stays in the inbox, the timeline and the logs.

// maxSentences is the most a comment says.
const maxSentences = 3

// criteriaUpdated says a decision rewrote the ticket's criteria, which its
// description now has.
const criteriaUpdated = "The acceptance criteria of this ticket were updated after a decision."

// editRequest asks a person to make the change from old's criteria to
// desc's, which afm could not write itself.
func editRequest(old, desc string) string {
	was, now := tracker.CriteriaItems(old), tracker.CriteriaItems(desc)
	var asks []string
	if added := missingFrom(now, was); len(added) > 0 {
		asks = append(asks, "add "+quoted(added)+" to")
	}
	if dropped := missingFrom(was, now); len(dropped) > 0 {
		asks = append(asks, "remove "+quoted(dropped)+" from")
	}
	if len(asks) == 0 {
		return "Please check the acceptance criteria of this ticket, which afm could not edit."
	}
	return fmt.Sprintf("Please %s the acceptance criteria of this ticket, because afm could not edit them.", strings.Join(asks, " and "))
}

// missingFrom are the items not in others.
func missingFrom(items, others []string) []string {
	return slices.DeleteFunc(slices.Clone(items), func(i string) bool {
		return slices.ContainsFunc(others, func(o string) bool { return tracker.SameCriterion(i, o) })
	})
}
