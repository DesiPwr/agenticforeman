package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket split off another to run before it blocks it in the tracker and
// merges first, so it never waits for that source to merge: such a wait and
// the tracker's link would point opposite ways, and each ticket would wait
// for the other.

// EventSplitWaitRefused is written when a split's builder reported needing
// the ticket it was split off merged first, and afm refused that wait back
// to it. Its subject is the split, its body the source.
const EventSplitWaitRefused = "split_wait_refused"

// splitSources are the run's split tickets that merge before their source,
// each to the ticket it was split off, as applying their split recorded
// (StepLinked). One linked otherwise may wait for its source. A
// step with no link is from before splits could run first, when every
// split blocked its source. A store that cannot be read gives none, which is logged.
func (s *Scheduler) splitSources(ctx context.Context) map[string]string {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventDecisionApplied)
	if err != nil {
		s.log.Warn("read the run's split tickets", "err", err)
		return nil
	}
	out := map[string]string{}
	for _, e := range evs {
		var b appliedBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Step != StepLinked || b.Filed == "" {
			continue
		}
		first := splitLink{from: b.Filed, to: b.Ticket, kind: tracker.LinkBlocks}
		if b.Link == "" || b.Link == first.String() {
			out[b.Filed] = b.Ticket
		}
	}
	return out
}

// readSplits takes the run's split tickets into l, for mergeWaits.
func (s *Scheduler) readSplits(ctx context.Context, l *loop) {
	l.splitOf = s.splitSources(ctx)
}

// notOwnSource is keys without the ticket key was split off.
func (l *loop) notOwnSource(key string, keys []string) []string {
	src, ok := l.splitOf[key]
	if !ok {
		return keys
	}
	return slices.DeleteFunc(keys, func(k string) bool { return k == src })
}

// sourceRefusal is the prompt refusing a split's wait for its source.
func sourceRefusal(split, source string) string {
	return fmt.Sprintf("You reported blocked until %s merges, but afm refuses that wait: %s was split off %s, so %s blocks %s in the tracker and merges first. "+
		"%s does not wait for %s to merge, or each would wait for the other. "+
		"Build this ticket on the base branch as it is, without %s's work: what %s needs from this ticket comes after it merges. "+
		"Your work is in this worktree as you left it. Finish the ticket, commit, and end with your afm-report block.",
		source, split, source, split, source, split, source, source, source)
}

// refuseSourceWait sends a split's builder that reported blocked on its
// source back to work, once a job, with why: it merges first, so it never
// waits for its source. Any other report is returned as it was.
func (j *job) refuseSourceWait(ctx context.Context, res runtime.Result) (runtime.Result, error) {
	if j.sourceRefused || res.Report == nil || res.Report.Status != "blocked" {
		return res, nil
	}
	src := j.s.splitSources(ctx)[j.t.Key]
	if src == "" || !regexp.MustCompile(`\b`+regexp.QuoteMeta(src)+`\b`).MatchString(res.Report.Summary) {
		return res, nil
	}
	j.sourceRefused = true
	j.s.log.Info("a split's builder waited for the ticket it came from; refused back to it", "ticket", j.t.Key, "source", src)
	j.s.appendEvent(ctx, store.Event{Kind: EventSplitWaitRefused, Subject: j.t.Key, Body: src})
	return j.resume(ctx, sourceRefusal(j.t.Key, src))
}

// AskerWaitCycle asks the decisions naming a wait one way and a tracker
// blocker the other. Unlike afm's own, the run's architect applies their
// answers, writing the order chosen as a tracker link.
const AskerWaitCycle = "wait-cycle"

// againstBlocker reports whether cycle is a wait for a merge one way and a
// tracker blocker the other: only a person can say which is right.
func againstBlocker(cycle []waitEdge) bool {
	return slices.ContainsFunc(cycle, func(e waitEdge) bool { return e.kind == waitBlocker }) &&
		slices.ContainsFunc(cycle, func(e waitEdge) bool { return e.kind == waitMerge })
}

// EventWaitCycleAsked is written once a run for each wait cycle afm named
// as a decision; its subject is the decision's subject, its body the
// question. A cycle asked about is never asked again in the run, open or
// answered, since breakCycle meets it on every poll until the answer is
// applied, and after an answer that keeps it.
const EventWaitCycleAsked = "wait_cycle_asked"

// cycleAsked reports whether the run already asked question about a wait
// cycle. A store that cannot be read reports true, so a failing read never
// files duplicates; the next poll tries again.
func (s *Scheduler) cycleAsked(ctx context.Context, question string) bool {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventWaitCycleAsked)
	if err != nil {
		s.log.Warn("read the wait cycles already asked about", "err", err)
		return true
	}
	return slices.ContainsFunc(evs, func(e store.Event) bool { return e.Body == question })
}

// askCycle names cycle, a wait against a tracker blocker afm can end no
// wait of, as a decision for the operator, once a run: the tickets it
// names, and how to settle it. The decision holds neither ticket.
func (s *Scheduler) askCycle(ctx context.Context, cycle []waitEdge, what string) {
	if s.d.Decisions == nil {
		return
	}
	question := "A wait and a tracker blocker point opposite ways: " + what + ". Which merges first?"
	if s.cycleAsked(ctx, question) {
		return
	}
	blocked, blocker := blockerOf(cycle)
	var tickets []string
	for _, e := range cycle {
		tickets = append(tickets, e.from)
	}
	slices.Sort(tickets)
	d, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: AskerWaitCycle,
		Kind: store.PersonDecisionOperator, Question: question, Tickets: slices.Compact(tickets),
		Options: []string{
			fmt.Sprintf("Keep the tracker link: %s merges first, and nothing waits for %s to merge before it", blocker, blocked),
			fmt.Sprintf("The wait is right: %s merges first; a person removes the link %s blocks %s and links %s as blocking %s", blocked, blocker, blocked, blocked, blocker),
		},
		Recommended: 1,
		Reason:      "a person set the tracker link; the wait came from afm's plan or a builder's report, which afm can drop"})
	if err != nil {
		s.log.Warn("name a wait cycle as a decision", "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: EventWaitCycleAsked, Subject: decision.Subject(d.ID), Body: question})
}

// blockerOf is the first tracker blocker of cycle: the ticket waiting, and
// its blocker.
func blockerOf(cycle []waitEdge) (string, string) {
	i := slices.IndexFunc(cycle, func(e waitEdge) bool { return e.kind == waitBlocker })
	return cycle[i].from, cycle[i].to
}

// cycleWords are the waits of cycle as the person reads them.
func cycleWords(cycle []waitEdge) string {
	waits := make([]string, len(cycle))
	for i, c := range cycle {
		waits[i] = c.String()
	}
	return strings.Join(waits, "; ")
}
