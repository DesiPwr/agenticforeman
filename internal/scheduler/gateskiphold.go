package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A review gate that could not run checks the pack does not let it skip
// holds the ticket. When every one it could not run has a
// suggested gate_may_skip entry, so none names a gate_must_run check, afm
// asks the operator, on one item for the ticket, whether its later rounds
// may skip them. The gate words one unrunnable check differently each
// round, so a pack entry added for one round missed the next and the
// ticket stalled again; an allowance given here is
// matched against the earlier wording and its entry, not only the pack's
// list.

// GateSkipQuestion begins afm's item on checks a review gate could not run;
// the ticket's key follows it.
const GateSkipQuestion = "The review gate could not run these checks for "

// The options of the gate skip item, the first recommended. A later round
// matches an item by its words, so the skip says which items it covers
// rather than promising every wording.
const (
	GateSkipOptionSkip = "Skip them for this ticket: its later review rounds leave out an item that shares most of these words, " +
		"names the same check, or asks after the latest version of the same thing; an item on any other check still holds it"
	gateSkipOptionHold = "Keep it held: I will see to these checks"
)

// gateSkipOptionSkipBefore is the skip as items filed before it said what
// it covers worded it; their answers still allow their items.
const gateSkipOptionSkipBefore = "Skip them for this ticket: its later review rounds leave them out, however the gate words them"

// skipChosen reports whether d was answered with the skip, in either wording.
func skipChosen(d store.PersonDecision) bool {
	o := d.Options[d.Answer-1]
	return o == GateSkipOptionSkip || o == gateSkipOptionSkipBefore
}

// gateSkipEntry sits between an item and its suggested entry on each line
// of the question; an entry is made of words, so holds no quote.
const gateSkipEntry = `; entry "`

// gateIncomplete is a review gate's outcome that could not run in full, as
// a stall's cause, so the stall can offer to skip what it could not run.
type gateIncomplete struct{ outcome review.Outcome }

func (e gateIncomplete) Error() string { return e.outcome.Report() }

// skippable are the items the gate could not run when every one has a
// suggested entry, none otherwise: an item with none names a check the
// pack says must run, or the gate ran out of time, and skipping the rest
// would not unblock the ticket.
func (e gateIncomplete) skippable() []review.SkipSuggestion {
	ss := e.outcome.Suggested
	items := make([]string, len(ss))
	for i, s := range ss {
		items[i] = s.Item
	}
	if len(ss) == 0 || strings.Join(items, "; ") != e.outcome.Incomplete {
		return nil
	}
	return ss
}

// gateSkips are the items cause offers to skip, if it is an incomplete gate.
func gateSkips(cause error) []review.SkipSuggestion {
	var gi gateIncomplete
	if !errors.As(cause, &gi) {
		return nil
	}
	return gi.skippable()
}

func gateSkipQuestion(key string, ss []review.SkipSuggestion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s, each with the gate_may_skip entry that would skip it:\n", GateSkipQuestion, key)
	for _, s := range ss {
		fmt.Fprintf(&b, "- %s%s%s\"\n", s.Item, gateSkipEntry, s.Entry)
	}
	fmt.Fprintf(&b, "May %s's later review rounds skip them, and items on the same checks worded differently?", key)
	return b.String()
}

// gateSkipDecision reports whether d is afm's item on checks a review gate
// could not run for one ticket.
func gateSkipDecision(d store.PersonDecision) bool {
	return d.Asker == decision.AskerAfm && strings.HasPrefix(d.Question, GateSkipQuestion) && len(d.Tickets) == 1
}

// gateSkipItems reads back the items and entries d asked about.
func gateSkipItems(d store.PersonDecision) []review.SkipSuggestion {
	var out []review.SkipSuggestion
	for _, line := range strings.Split(d.Question, "\n") {
		rest, ok := strings.CutPrefix(line, "- ")
		i := strings.LastIndex(rest, gateSkipEntry)
		if !ok || i < 0 {
			continue
		}
		out = append(out, review.SkipSuggestion{Item: rest[:i], Entry: strings.TrimSuffix(rest[i+len(gateSkipEntry):], `"`)})
	}
	return out
}

// gateAllowances are the items ds, a ticket's decisions, let its review
// gate skip: those of each gate skip item answered with the skip.
func gateAllowances(ds []store.PersonDecision) []review.Allowance {
	var out []review.Allowance
	for _, d := range ds {
		if !gateSkipDecision(d) || d.State != store.PersonDecisionAnswered || !skipChosen(d) {
			continue
		}
		for _, s := range gateSkipItems(d) {
			out = append(out, review.Allowance{Decision: d.ID, Item: s.Item, Entry: s.Entry})
		}
	}
	return out
}

// gateAllowed are the not-run items a person let the ticket's review gate
// skip, in any run. A store that cannot be read gives none: the gate then
// holds what it could not run, as it did before.
func (j *job) gateAllowed(ctx context.Context) []review.Allowance {
	src, ok := j.s.d.Store.(Asks)
	if !ok {
		return nil
	}
	ds, err := src.TicketPersonDecisions(ctx, j.t.Key)
	if err != nil {
		j.s.log.Warn("read the checks the review gate may skip for the ticket; it holds on any it cannot run", "ticket", j.t.Key, "err", err)
		return nil
	}
	return gateAllowances(ds)
}

// holdOnGateSkip holds a ticket whose review gate could not run only checks
// it suggested entries for, on afm's item asking whether to skip them, and
// reports whether it did. With no inbox, or an item that cannot be filed,
// the stall goes on as any other.
func (s *Scheduler) holdOnGateSkip(ctx context.Context, st *stalled) bool {
	if len(st.skips) == 0 || s.d.Decisions == nil {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	key := st.t.Key
	d, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
		Kind: store.PersonDecisionOperator, Question: gateSkipQuestion(key, st.skips), Tickets: []string{key}, Hold: []string{key},
		Options: []string{GateSkipOptionSkip, gateSkipOptionHold}, Recommended: 1,
		Reason: "None of them names a check the pack's gate_must_run says must run, and the gate words one check differently " +
			"each round, so a gate_may_skip entry added for this round may miss the next"})
	if err != nil {
		s.log.Warn("ask whether the review gate may skip what it could not run; the stall goes on as any other", "ticket", key, "err", err)
		return false
	}
	why := fmt.Sprintf("the review gate could not run checks the pack does not let it skip; decision %d asks whether it may", d.ID)
	b := st.body()
	b.Decision = why
	s.stallEvent(ctx, key, EventStallHeld, b)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: decision.Waits(d), Branch: st.sb.Branch, PR: st.pr, Attempts: st.attempt})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket: %s. Answering %q builds it again, and its later review rounds "+
		"skip items on the same checks, even worded differently; an item on another check holds it again.\n\nWork is kept: %s.", why, GateSkipOptionSkip, st.kept))
	s.log.Warn("held on checks the review gate could not run", "ticket", key, "decision", d.ID)
	return true
}

// applyGateSkip carries out an answered gate skip item, from
// applyServerAnswers' pass over afm's answered items: skipping resumes its
// ticket, whose later rounds' gate is given the allowance; keeping it held
// leaves it for a person. A resume that fails is tried again next poll.
func (s *Scheduler) applyGateSkip(ctx context.Context, d store.PersonDecision) {
	a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
	skip := skipChosen(d)
	for _, key := range d.Hold {
		if !skip {
			detail := "It stays held until a person resumes it, the review gate not having run those checks."
			s.applyStep(ctx, a, key, StepKept, detail)
			a.changed[key] = append(a.changed[key], detail)
			continue
		}
		note := fmt.Sprintf("The review gate could not run some checks, and %s. Its later rounds skip them; carry on with the ticket.", chosen(d))
		err := s.resumeByDecision(ctx, key, store.Resume{TicketKey: key, By: d.AnsweredBy, Note: note,
			Reason: fmt.Sprintf(reasonHeldForDecision+"%d: %s", d.ID, GateSkipQuestion+key), Session: s.builderSession(ctx, key, d.RunID)})
		if err != nil {
			s.log.Warn("resume a ticket held on checks the review gate could not run; the next poll tries again", "ticket", key, "decision", d.ID, "err", err)
			return
		}
		detail := "Builds again; its later review rounds skip items on the checks the gate could not run, even worded differently, and hold on any other."
		s.applyStep(ctx, a, key, StepResumed, detail)
		a.changed[key] = append(a.changed[key], detail)
	}
	for _, key := range d.Hold {
		s.appliedComment(ctx, a, key)
	}
	s.markApplied(ctx, d)
}
