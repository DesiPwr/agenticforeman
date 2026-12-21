package scheduler

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// StepWaitsMerge is the applied step of a held ticket the answer keeps
// held until another ticket merges, as its Waits records.
const StepWaitsMerge = "waits_merge"

// DecisionMergeWaits is the wait of a ticket decision id holds until after
// merges: "waits for X to merge (decision N)". afm serve's sweep
// reads it back and resumes the ticket once after's pull request merges.
func DecisionMergeWaits(after string, id int64) string {
	return fmt.Sprintf("waits for %s to merge (decision %d)", after, id)
}

// ClosedMergeWaits is the wait once the ticket waited for is closed
// without merging, why saying how ("X's pull request #1871 was
// closed without merging"): the ticket stays held for a person.
func ClosedMergeWaits(after string, id int64, why string) string {
	return fmt.Sprintf("%s, but %s, so it stays held until a person resumes it (afm resume)", DecisionMergeWaits(after, id), why)
}

// DecisionMerge is a held ticket's wait for another ticket's merge, as an
// answered decision asked.
type DecisionMerge struct {
	After    string // the ticket it waits for
	Decision int64
	Closed   bool // After was closed without merging; only a person resumes it
}

var decisionMergeWait = regexp.MustCompile(`^waits for ([A-Z][A-Z0-9]*-\d+) to merge \(decision (\d+)\)`)

// DecisionMergeWait reads waits back as DecisionMergeWaits or
// ClosedMergeWaits wrote it, and reports whether it was one.
func DecisionMergeWait(waits string) (DecisionMerge, bool) {
	m := decisionMergeWait.FindStringSubmatch(waits)
	if m == nil {
		return DecisionMerge{}, false
	}
	id, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return DecisionMerge{}, false
	}
	return DecisionMerge{After: m[1], Decision: id, Closed: len(waits) > len(m[0])}, true
}

// WaitsForDecisionMerge reports whether t is held waiting for another
// ticket's merge that may still come.
func WaitsForDecisionMerge(t store.Ticket) bool {
	w, ok := DecisionMergeWait(t.Waits)
	return ok && !w.Closed && t.State == StateHeld
}

// keepMergeWaiting keeps t held as a run continues when a decision holds
// it until another ticket merges: afm serve's sweep resumes it on that
// merge, never a continued run. It reports whether it did.
func keepMergeWaiting(l *loop, t store.Ticket) bool {
	if !WaitsForDecisionMerge(t) {
		return false
	}
	l.keepHeld(t.Key)
	return true
}

// MergedWaitNote is the builder's note when the ticket decision d held it
// for merged: what merged, then the decision as its next instruction.
func MergedWaitNote(d store.PersonDecision, after, merged string) string {
	return fmt.Sprintf("%s merged (%s), which decision %d held this ticket for. Merge the base branch into your branch first.\n\n%s",
		after, merged, d.ID, decisionPrompt(d, nil))
}

// withAnswerOrders adds to the architect's orders each wait for a merge the
// answer itself names (plan.AnswerOrders), so an answer such as "resume
// X only after Y merges" is carried out even when the architect
// left it out.
func withAnswerOrders(orders []plan.Order, d store.PersonDecision) []plan.Order {
	for _, o := range plan.AnswerOrders(d) {
		if !slices.ContainsFunc(orders, func(x plan.Order) bool { return x.Ticket == o.Ticket }) {
			orders = append(orders, o)
		}
	}
	return orders
}

// waitForMerge keeps a ticket the decision held held until after merges,
// with the wait recorded on it, rather than resuming it into a queue the
// tracker may or may not block: afm serve's sweep resumes it with the
// decision once after's pull request merges, by afm or outside it.
func (s *Scheduler) waitForMerge(ctx context.Context, l *loop, a *applying, key, after string) {
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		t = store.Ticket{Key: key, Repo: s.repoOf(key)}
	case err != nil:
		s.log.Warn("read a ticket to hold it for a merge", "ticket", key, "err", err)
		return
	}
	t.State, t.Waits = StateHeld, DecisionMergeWaits(after, a.d.ID)
	s.save(ctx, t)
	l.keepHeld(key)
	s.applyStep(ctx, a, key, StepWaitsMerge, fmt.Sprintf("Held until %s merges; afm resumes it with the decision then.", after))
	a.changed[key] = append(a.changed[key], fmt.Sprintf("It stays held until %s merges, and afm resumes it with the decision then, with no person step.", after))
	s.log.Info("held until another ticket merges, by a decision", "ticket", key, "after", after, "decision", a.d.ID)
}
