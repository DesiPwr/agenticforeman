package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// keepHeld keeps a ticket an earlier start left held or stalled for a
// person as it was: its row is left alone, with its reason, branch and pull
// request, so afm resume and afm rework find it, and it is not listed again.
func (l *loop) keepHeld(key string) {
	l.seen[key] = true
	l.touched(key)
}

// heldPR is the open pull request of a ticket held or stalled for a person
// after it opened, as the store keeps it, made one the run waits on so a
// person's rework sends it back. The run left it out of those it waits on
// when it held it, before a restart or not. It reports whether there was
// one.
func (s *Scheduler) heldPR(ctx context.Context, l *loop, key string) (waitingPR, bool) {
	if l.merged[key] || l.closed[key] {
		return waitingPR{}, false
	}
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read the reworked ticket", "ticket", key, "err", err)
		}
		return waitingPR{}, false
	}
	if (t.State != StateHeld && t.State != StateStalled) || t.PR == 0 {
		return waitingPR{}, false
	}
	w := waitingPR{pr: t.PR, sb: sandbox.Sandbox{Key: key, Branch: t.Branch}, t: s.trackerTicket(ctx, key),
		session: s.builderSessions(ctx, s.cfg.RunID)[key], attempt: max(t.Attempts, 1)}
	l.waiting[key] = w
	return w, true
}

// heldStallKinds are the stall events that leave a ticket for a person, the
// last of them unanswered: a retry builds it again.
var heldStallKinds = []string{EventStalled, EventStallAsked, EventStallSplit, EventStallHeld}

// repairRequeued restores a ticket an earlier continue wrongly listed
// queued, as an earlier afm did to held and stalled tickets: queued
// waiting for the tracker, in progress there because afm moved it, and a
// stall its last word. It is held again with the pull request its stall
// events name. Any other queued ticket is listed as usual.
func (s *Scheduler) repairRequeued(ctx context.Context, l *loop, t store.Ticket, c *carried) {
	if t.Waits != WaitTracker {
		return
	}
	evs, ok := s.leftForPerson(ctx, t.Key)
	if !ok || s.trackerTicket(ctx, t.Key).Status != s.cfg.InProgressState {
		return
	}
	for _, e := range evs {
		var b stallBody
		if json.Unmarshal([]byte(e.Body), &b) == nil {
			c.pr, c.attempt = max(b.PR, c.pr), max(b.Attempt, c.attempt)
		}
	}
	s.save(ctx, store.Ticket{Key: t.Key, State: StateHeld, Branch: c.branch, PR: c.pr, Attempts: max(c.attempt, 1)})
	s.log.Info("held again: an earlier continue listed it queued", "ticket", t.Key, "pr", c.pr)
	l.keepHeld(t.Key)
}

// leftForPerson reads the ticket's stall events in the run, oldest first,
// and reports whether a stall left it for a person: the last of them, after
// any resume, continue or hold for a wait, is a stall nobody answered with
// a retry.
func (s *Scheduler) leftForPerson(ctx context.Context, key string) ([]store.Event, bool) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, slices.Concat(StallEventKinds, []string{EventResumed, EventContinued, EventHeldWaiting})...)
	if err != nil {
		s.log.Warn("read the ticket's stalls", "ticket", key, "err", err)
		return nil, false
	}
	return evs, len(evs) > 0 && slices.Contains(heldStallKinds, evs[len(evs)-1].Kind)
}

// stuckWhy says why a planned ticket that is not ready can never become
// ready, read once a run: afm moved it in progress and is not building it,
// so nobody moves it back. A ticket waiting for a person to ready it is not
// stuck, nor one waiting its turn in the queue.
func (s *Scheduler) stuckWhy(ctx context.Context, l *loop, key string) (string, bool) {
	if w := l.waits[key]; w == WaitTracker || queuedWait(w) {
		return "", false
	}
	if st := s.trackerTicket(ctx, key).Status; st == "" || st != s.cfg.InProgressState || st == s.cfg.Query.State {
		return "", false
	}
	return fmt.Sprintf("stuck: it is %s in the tracker, where afm moved it, but nothing is building it, so it never becomes ready; "+
		"resume it to build it again", s.cfg.InProgressState), true
}

// markStuck holds a stuck ticket with why, once, so it is shown for a
// person to resume rather than as waiting forever.
func (s *Scheduler) markStuck(ctx context.Context, l *loop, key, why string) {
	l.stuck[key] = why
	delete(l.waits, key)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: why})
	s.appendEvent(ctx, store.Event{Kind: EventTicketState, Subject: key, Body: StateHeld})
	s.log.Warn("stuck", "ticket", key, "reason", why)
}
