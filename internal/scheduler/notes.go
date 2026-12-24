package scheduler

import (
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket's comments are for the people who read it: something they must
// do, or a change to the ticket. How afm runs (a stall, a hold, a decision
// about either, an edit of its own that failed) stays in the inbox, the
// timeline and the logs.

// maxSentences is the most a comment says.
const maxSentences = 3

// criteriaUpdated says a decision rewrote the ticket's criteria, which its
// description now has.
const criteriaUpdated = "The acceptance criteria of this ticket were updated after a decision."

// leaveToOperator keeps a change to key's criteria that afm could not write
// for the operator, whose inbox lists it until they close it. One that
// changes no criterion leaves them nothing to do.
func (s *Scheduler) leaveToOperator(ctx context.Context, key string, add, remove []string, why string) {
	if len(add)+len(remove) == 0 {
		return
	}
	_, err := s.d.Store.AddCriteriaEdit(ctx, store.CriteriaEdit{RunID: s.cfg.RunID, Ticket: key, Add: add, Remove: remove, Why: why})
	if err != nil {
		s.log.Warn("keep a criteria edit for the operator", "ticket", key, "add", add, "remove", remove, "err", err)
	}
}

// missingFrom are the items not in others.
func missingFrom(items, others []string) []string {
	return slices.DeleteFunc(slices.Clone(items), func(i string) bool {
		return slices.ContainsFunc(others, func(o string) bool { return tracker.SameCriterion(i, o) })
	})
}
