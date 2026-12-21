package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventContinued is written when a build takes up a ticket an earlier start
// of the run, or an earlier run, left unfinished: its body is a
// continuedBody. Session is empty when a new builder started.
const EventContinued = "continued"

type continuedBody struct {
	Session string `json:"session,omitempty"`
	Branch  string `json:"branch,omitempty"`
	PR      int    `json:"pr,omitempty"`
	FromRun int64  `json:"from_run"`
}

// carried is a ticket's work left by an earlier start: its branch, open pull
// request and builder session, each empty when there is none, from run.
type carried struct {
	run     int64
	branch  string
	pr      int
	session string
	attempt int
	// ended is set once the session ended its turn after afm restarted,
	// with no afm to see it: the build goes on from that turn.
	ended bool
	// restarted is set for a build afm stopped and continues after it
	// started again: its base is merged in only when a dry merge conflicts.
	restarted bool
	// round is what a round on the open pull request asks, when it is
	// handed to the worker the ticket is pinned to.
	round string
	// mergeBase is set for a base update round handed to a pinned worker,
	// which merges the base into the branch before its builder runs.
	mergeBase bool
	// turn says, for a ticket's next turn moved to a worker for plan usage,
	// which turn it is and why it moved; "" otherwise.
	turn string
	// review says the ticket's next step is its review, not a build: its
	// gate was refused for plan usage after its build was done.
	review bool
}

// carryOn takes up what this run left when it last stopped, as a server
// restart stops it, so nothing is rebuilt from scratch: open pull requests
// go on waiting, merged and closed ones are known, and tickets that were
// building are put back in the ready state to be resumed in their sessions.
// A run new to its tickets has none of these, and takes up instead the open
// pull requests an earlier run left for its planned tickets. A store that
// cannot be read starts the run as if it were new.
func (s *Scheduler) carryOn(ctx context.Context, l *loop) {
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read what this run left when it stopped", "err", err)
		return
	}
	sessions := s.builderSessions(ctx, s.cfg.RunID)
	had := map[string]bool{}
	for _, t := range saved {
		had[t.Key] = true
		c := &carried{run: s.cfg.RunID, branch: t.Branch, pr: t.PR, session: sessions[t.Key], attempt: t.Attempts}
		// Parked by a decision: out of the run until a person names it,
		// however long ago the park was answered.
		t = s.reparkLegacy(ctx, t)
		if keepMergeWaiting(l, t) || s.unparkEarlierRuns(ctx, l, t, c) || s.keepParked(ctx, l, t, c) || s.repairDecisionResume(ctx, l, t, c) {
			continue
		}
		switch t.State {
		case StateReview:
			s.waitOrReview(ctx, l, t.Key, c)
		case StateDone:
			l.seen[t.Key], l.left[t.Key], l.merged[t.Key] = true, true, true
		case StateClosed:
			l.seen[t.Key], l.left[t.Key], l.closed[t.Key] = true, true, true
		case StateDropped:
			// Out of the run: closed in the tracker or dropped by hand.
			l.keepHeld(t.Key)
			l.dropped[t.Key] = true
		case StateBuilding, StateInterrupted:
			s.continueBuild(ctx, l, t.Key, c)
		case StateStalled:
			evs, _ := s.leftForPerson(ctx, t.Key)
			if !s.resumeAfmHold(ctx, l, t, c, evs) {
				l.keepHeld(t.Key)
			}
		case StateHeld:
			// Any other hold (a wait, the plan, a decision) is listed again
			// and held again, or built, as the live run would.
			if evs, ok := s.leftForPerson(ctx, t.Key); ok && !s.resumeAfmHold(ctx, l, t, c, evs) {
				l.keepHeld(t.Key)
			}
		case StateResumed:
			// A person resumed it before the restart: it is built again on
			// its branch, toward its pull request, once the tracker lists it.
			l.continuing[t.Key] = c
		case StateQueued:
			s.repairRequeued(ctx, l, t, c)
		case StateMoved:
			// A person's resume moved it to a new run, which builds it:
			// this run neither builds it nor counts it as its own.
			l.keepHeld(t.Key)
		}
	}
	s.takeUpEarlierPRs(ctx, l, had)
	left := map[string]bool{}
	for key := range l.continuing {
		left[key] = true
	}
	l.leftByRestart(left)
}

// builderSessions are the newest builder session of each ticket in a run.
func (s *Scheduler) builderSessions(ctx context.Context, runID int64) map[string]string {
	out := map[string]string{}
	all, err := s.d.Store.ListSessions(ctx, runID)
	if err != nil {
		s.log.Warn("read the run's builder sessions", "run", runID, "err", err)
		return out
	}
	for _, sess := range all {
		if sess.Role == "builder" && sess.TicketKey != "" {
			out[sess.TicketKey] = sess.ID
		}
	}
	return out
}

// takeUpPR makes the ticket's open pull request one this run waits on, as
// if it had just opened it.
func (s *Scheduler) takeUpPR(ctx context.Context, l *loop, key string, c *carried) {
	t := s.trackerTicket(ctx, key)
	l.seen[key], l.left[key] = true, true
	l.waiting[key] = waitingPR{pr: c.pr, sb: sandbox.Sandbox{Key: key, Branch: c.branch}, t: t, session: c.session, attempt: max(c.attempt, 1)}
	s.log.Info("waiting on the pull request it left open", "ticket", key, "pr", c.pr, "from_run", c.run)
}

// continueBuild keeps the ticket's work, and the leases it held, for its
// next build and puts it back in the ready state, where a crash left it in
// progress, so it is listed and built again under the same rules as any
// ready ticket, ahead of those wanting its surfaces.
func (s *Scheduler) continueBuild(ctx context.Context, l *loop, key string, c *carried) {
	c.restarted = true
	l.continuing[key] = c
	s.keepLeases(ctx, l, key)
	if err := s.moveTo(ctx, key, s.cfg.Query.State); err != nil {
		s.log.Warn("put a ticket afm stopped building back in the ready state", "ticket", key, "err", err)
	}
	s.log.Info("continues building where afm stopped", "ticket", key, "session", c.session)
}

// takeUpEarlierPRs takes up, for each planned ticket this run has not seen,
// the pull request an earlier run left open: one the tracker lists as ready
// is built again on its branch, and any other is waited on, or reviewed
// (waitOrReview), so no ticket ever gets a second pull request.
func (s *Scheduler) takeUpEarlierPRs(ctx context.Context, l *loop, had map[string]bool) {
	p := s.planNow()
	if p == nil {
		return
	}
	for _, key := range p.Keys() {
		if had[key] {
			continue
		}
		c := s.earlierPR(ctx, key)
		if c == nil {
			continue
		}
		t := s.trackerTicket(ctx, key)
		if t.Status == s.cfg.Query.State {
			l.continuing[key] = c
			continue
		}
		if !s.waitOrReview(ctx, l, key, c) {
			continue
		}
		s.save(ctx, store.Ticket{Key: key, State: StateReview, Branch: c.branch, PR: c.pr, Attempts: max(c.attempt, 1)})
	}
}

// earlierPR is the pull request an earlier run left open for the ticket,
// nil when none did.
func (s *Scheduler) earlierPR(ctx context.Context, key string) *carried {
	t, err := s.d.Store.LatestTicketElsewhere(ctx, s.cfg.RunID, key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read the ticket's earlier runs", "ticket", key, "err", err)
		}
		return nil
	}
	if !leftOpen(t.State) || t.PR == 0 || t.Branch == "" {
		return nil
	}
	return &carried{run: t.RunID, branch: t.Branch, pr: t.PR, session: s.builderSessions(ctx, t.RunID)[key], attempt: t.Attempts}
}

// leftOpen reports whether an earlier run's row in state may have left its
// pull request open for a later run: one in review, and one a person's
// resume moved to a new run. A resume saves the row resumed and
// then moved, and the new run may start between the two, so both count.
func leftOpen(state string) bool {
	return state == StateReview || state == StateMoved || state == StateResumed
}

// trackerTicket reads the ticket from the tracker, or knows only its key
// when the tracker cannot say.
func (s *Scheduler) trackerTicket(ctx context.Context, key string) tracker.Ticket {
	t, err := s.d.Tracker.Get(ctx, key)
	if err != nil {
		s.log.Warn("read the ticket", "ticket", key, "err", err)
		return tracker.Ticket{Key: key}
	}
	return t
}

// takeCarried is the work an earlier start left for the ticket about to be
// built, taken so it is used once: what carryOn found, or else an open pull
// request an earlier run left for it.
func (s *Scheduler) takeCarried(ctx context.Context, l *loop, key string) *carried {
	l.touched(key)
	if c, ok := l.continuing[key]; ok {
		delete(l.continuing, key)
		return c
	}
	return s.earlierPR(ctx, key)
}

// carriedTurn is the first turn of a ticket an earlier start left
// unfinished: its builder session goes on in the kept worktree, or a new
// builder starts told where the earlier work is.
func (j *job) carriedTurn(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	c := j.carried
	b := continuedBody{Branch: j.sb.Branch, PR: c.pr, FromRun: c.run}
	// The worktree is always at the same place, so the session finds its
	// work there whether the worktree was kept or made again on the branch.
	if c.session == "" {
		j.continuedEvent(ctx, b)
		req.Brief += continuedBrief(c)
		return j.s.d.Builder.Start(ctx, req) //nolint:wrapcheck // buildTurns wraps
	}
	if c.ended {
		return j.endedTurnResult(ctx, b), nil
	}
	b.Session = c.session
	j.continuedEvent(ctx, b)
	j.session = c.session
	if err := j.s.d.Store.SaveSession(ctx, store.Session{ID: j.session, RunID: j.s.cfg.RunID, TicketKey: j.t.Key,
		Role: "builder", Runtime: j.s.cfg.Runtime}); err != nil {
		j.s.log.Warn("record session", "ticket", j.t.Key, "err", err)
	}
	return j.resume(ctx, continuedPrompt(c)+j.notes())
}

func (j *job) continuedEvent(ctx context.Context, b continuedBody) {
	body, err := json.Marshal(b)
	if err != nil {
		j.s.log.Warn("encode continue", "ticket", j.t.Key, "err", err)
		return
	}
	j.s.appendEvent(ctx, store.Event{Kind: EventContinued, Subject: j.t.Key, Body: string(body)})
}

// continuedPrompt is the first prompt of a builder session that goes on
// after afm stopped.
func continuedPrompt(c *carried) string {
	if c.pr != 0 {
		return fmt.Sprintf(`afm stopped while this ticket was at work, and has taken it up again on its branch, whose pull request %d is open.
The branch is in this worktree. Check it still meets the ticket, finish what is left, commit, and end with your afm-report block. afm pushes to the same pull request.`, c.pr)
	}
	return `afm stopped while you worked on this ticket, and has taken it up again.
Your work is in this worktree as you left it. Check where you were, finish the ticket, commit, and end with your afm-report block.`
}

// continuedBrief tells a new builder of a ticket afm stopped where the
// earlier work is.
func continuedBrief(c *carried) string {
	if c.pr != 0 {
		return fmt.Sprintf("\nafm stopped while this ticket was at work. Its branch, with pull request %d open, is this worktree: build on it.\n", c.pr)
	}
	return "\nafm stopped while this ticket was at work. Any earlier work is in this worktree: carry on from it.\n"
}
