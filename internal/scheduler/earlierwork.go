package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Earlier is a ticket's earlier work that a worker builds on: its
// pushed branch and open pull request, and what its new builder is told of
// them, as the conductor's builder session cannot move. URL and Summary are
// the pull request's address and description, which the conductor fills in
// when it can read them; Findings the latest afm review's, CI the checks
// red on the pull request, and Note a person's latest note on the ticket.
type Earlier struct {
	Branch   string
	PR       int
	URL      string
	Summary  string
	Findings []string
	CI       []string
	Note     string
	// Round is what a round on the open pull request asks of the builder,
	// as the conductor's own builder would be told it, when the round is
	// handed to the worker the ticket is pinned to; "" for none.
	Round string
	// MergeBase is set for a base update round: the worker merges the
	// base into the branch before its builder runs.
	MergeBase bool
	// Turn says which of the ticket's turns this is and why it moved here,
	// for a turn moved for plan usage; "" otherwise.
	Turn string
}

// Unpushed names the commits in a ticket's worktree on the conductor that
// its remote branch lacks. *sandbox.Manager is one.
type Unpushed interface {
	Unpushed(ctx context.Context, key, branch string) ([]string, error)
}

// Without it every ticket with earlier work would stay on the conductor.
var _ Unpushed = (*sandbox.Manager)(nil)

// peekCarried is the earlier work key would build on, as takeCarried finds
// it, without taking it.
func (s *Scheduler) peekCarried(ctx context.Context, l *loop, key string) *carried {
	if c, ok := l.continuing[key]; ok {
		return c
	}
	return s.earlierPR(ctx, key)
}

// leftOnConductor is why key's earlier work keeps it on the conductor
// rather than machine, "" when it has none or all of it is pushed. A
// worker starts from the pushed branch; commits only the conductor's
// worktree has would be lost to it.
func (s *Scheduler) leftOnConductor(ctx context.Context, l *loop, key, machine string) string {
	c := s.peekCarried(ctx, l, key)
	if c == nil {
		return ""
	}
	if _, ok := s.d.Workers.(OrderedWorkers); !ok {
		return fmt.Sprintf("afm cannot build on %s, as it cannot hand it the ticket's earlier work", machine)
	}
	u, ok := s.lane(key).Sandboxes.(Unpushed)
	if !ok {
		return fmt.Sprintf("afm cannot build on %s, as it cannot tell whether the ticket's worktree on the conductor has commits not pushed", machine)
	}
	commits, err := u.Unpushed(ctx, key, c.branch)
	if err != nil {
		return fmt.Sprintf("afm cannot build on %s, as it could not tell whether the ticket's worktree on the conductor has commits not pushed: %v", machine, err)
	}
	if len(commits) == 0 {
		return ""
	}
	return fmt.Sprintf("afm cannot build on %s, as the ticket's worktree on the conductor has %s not pushed to %s: %s",
		machine, plural(len(commits), "commit"), cmp.Or(c.branch, "its branch"), strings.Join(commits, "; "))
}

// plural is n things, spelled for a person.
func plural(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// earlierWork is what a worker's builder is told of c, key's earlier work,
// from the run that left it and this one; nil when there is none.
func (s *Scheduler) earlierWork(ctx context.Context, key string, c *carried) *Earlier {
	if c == nil {
		return nil
	}
	e := &Earlier{Branch: c.branch, PR: c.pr, Round: c.round, MergeBase: c.mergeBase, Turn: c.turn}
	evs := s.ticketEvents(ctx, key, []int64{c.run, s.cfg.RunID},
		review.EventReviewFindings, EventCIPassed, EventCIFailed, EventCIStalled, EventCIHeld, EventResumed, EventHoldAsked)
	for _, ev := range evs {
		switch ev.Kind {
		case review.EventReviewFindings:
			e.Findings = reviewLines(ev.Body)
		case EventCIPassed:
			e.CI = nil
		case EventCIFailed, EventCIStalled, EventCIHeld:
			var b ciBody
			if json.Unmarshal([]byte(ev.Body), &b) == nil {
				e.CI = b.Checks
			}
		case EventResumed:
			var b resumeBody
			if json.Unmarshal([]byte(ev.Body), &b) == nil && strings.TrimSpace(b.Note) != "" {
				e.Note = fmt.Sprintf("%s, resuming it: %s", cmp.Or(b.By, "a person"), strings.TrimSpace(b.Note))
			}
		case EventHoldAsked:
			var b HoldAsked
			if json.Unmarshal([]byte(ev.Body), &b) == nil && strings.TrimSpace(b.Reason) != "" {
				e.Note = fmt.Sprintf("%s, holding it: %s", cmp.Or(b.By, "a person"), strings.TrimSpace(b.Reason))
			}
		}
	}
	return e
}

// ticketEvents are key's events of kinds in runs, oldest first. A run that
// cannot be read adds none.
func (s *Scheduler) ticketEvents(ctx context.Context, key string, runs []int64, kinds ...string) []store.Event {
	var out []store.Event
	for _, run := range slices.Compact(slices.Sorted(slices.Values(runs))) {
		evs, err := s.d.Store.ListSubjectEvents(ctx, run, key, kinds...)
		if err != nil {
			s.log.Warn("read the ticket's earlier work", "ticket", key, "run", run, "err", err)
			continue
		}
		out = append(out, evs...)
	}
	slices.SortStableFunc(out, func(a, b store.Event) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// reviewLines are a review round's findings, one line each, and what it
// could not run.
func reviewLines(body string) []string {
	var r review.Recorded
	if json.Unmarshal([]byte(body), &r) != nil {
		return nil
	}
	var out []string
	for _, f := range r.Findings {
		out = append(out, fmt.Sprintf("%s %s: %s", f.Severity, f.Where(), f.Summary))
	}
	if r.Incomplete != "" {
		out = append(out, "the review could not run in full: "+r.Incomplete)
	}
	return out
}

// earlierBrief tells a worker's new builder of the ticket's earlier work.
func earlierBrief(e *Earlier) string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Earlier work\n\nThis ticket was worked on before, on another machine, whose builder session cannot move here. ")
	if e.PR != 0 {
		fmt.Fprintf(&b, "Its branch %s is this worktree, with pull request %d open: build on it, and afm pushes to the same pull request.\n",
			cmp.Or(e.Branch, "(the ticket's)"), e.PR)
	} else {
		fmt.Fprintf(&b, "Its pushed branch %s is this worktree: carry on from it.\n", cmp.Or(e.Branch, "(the ticket's)"))
	}
	if e.Turn != "" {
		fmt.Fprintf(&b, "\nThis is the ticket's next turn: %s.\n", e.Turn)
	}
	if s := strings.TrimSpace(e.Summary); s != "" {
		fmt.Fprintf(&b, "\nThe pull request's description:\n\n%s\n", s)
	}
	if len(e.Findings) > 0 {
		b.WriteString("\nafm's latest review of it found:\n")
		for _, f := range e.Findings {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	if len(e.CI) > 0 {
		fmt.Fprintf(&b, "\nCI was red on it, failing: %s.\n", strings.Join(e.CI, ", "))
	}
	if e.Note != "" {
		fmt.Fprintf(&b, "\nThe latest note from a person: %s\n", e.Note)
	}
	if r := strings.TrimSpace(e.Round); r != "" {
		fmt.Fprintf(&b, "\n## This round\n\n%s\n", r)
	}
	b.WriteString("\nCheck the branch still meets the ticket, fix what is open above, finish what is left and commit.\n")
	return b.String()
}
