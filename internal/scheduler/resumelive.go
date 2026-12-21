package scheduler

import (
	"context"
	"errors"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Why a planned ticket waits when the tracker's last read failed, and when
// a person resumed it in a running run that has not started it yet.
const (
	WaitTrackerUnread = "waits for the tracker, whose last read failed: "
	WaitResumeApplied = "resumed: starts when the run next reads the tracker"
)

// reopenResumed lets each ticket this run held, and a person resumed since,
// be listed again, so the run builds it at this listing as the tracker
// lists it ready: on its branch, toward its pull request, with the
// person's note. Without this a ticket the run already saw is never
// started again, however long the run goes on.
func (s *Scheduler) reopenResumed(ctx context.Context, l *loop) {
	saved, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the tickets people resumed", "err", err)
		return
	}
	var sessions map[string]string
	for _, t := range saved {
		if t.State != StateResumed || !l.seen[t.Key] {
			continue
		}
		if _, open := l.waiting[t.Key]; open && !l.inflight[t.Key] {
			// A stuck draft a person resumed: the run stops
			// waiting on it and builds it again toward it.
			delete(l.waiting, t.Key)
			delete(l.awaiting, t.Key)
		}
		// QA sent back a ticket this run merged: it is built
		// again on a new branch toward a new pull request, as its bounce
		// says, not on the merged ones.
		bounced := l.merged[t.Key]
		delete(l.merged, t.Key)
		if l.busy(t.Key) {
			continue
		}
		if sessions == nil {
			sessions = s.builderSessions(ctx, s.cfg.RunID)
		}
		delete(l.seen, t.Key)
		delete(l.left, t.Key)
		delete(l.stuck, t.Key)
		// The resume saved its own reason over the one last recorded, so
		// that one is forgotten: the ticket's next wait is saved even when
		// it is the same as before it was held.
		delete(l.waits, t.Key)
		c := &carried{run: s.cfg.RunID, branch: t.Branch, pr: t.PR, session: sessions[t.Key], attempt: t.Attempts}
		if bounced {
			c = &carried{run: s.cfg.RunID}
		}
		l.continuing[t.Key] = c
		l.touched(t.Key)
		s.log.Info("resumed by a person; listed again", "ticket", t.Key, "pr", t.PR)
	}
}

// busy reports whether the run is doing anything with the ticket: building
// it, waiting on its pull request, deciding its stall, or done with it.
func (l *loop) busy(key string) bool {
	_, open := l.waiting[key]
	return open || l.inflight[key] || l.stalls[key] != nil || l.retries[key] != nil || l.merged[key] || l.closed[key] || l.requestWaits[key] != nil
}

// trackerUnread records each planned ticket last shown waiting for the
// tracker as waiting for a read that failed, since the tracker did not say
// whether it lists it ready.
func (s *Scheduler) trackerUnread(ctx context.Context, l *loop, err error) {
	why := WaitTrackerUnread + err.Error()
	for key, wait := range l.waits {
		if wait == WaitTracker || strings.HasPrefix(wait, WaitTrackerUnread) {
			s.markQueued(ctx, l, key, why)
		}
	}
}

// keepWork keeps the branch, pull request and attempts a ticket has when a
// save that holds or queues it names none, so a ticket held after its pull
// request opened still has it for afm rework and afm resume.
func (s *Scheduler) keepWork(ctx context.Context, t *store.Ticket) {
	if (t.State != StateHeld && t.State != StateQueued) || t.Branch != "" || t.PR != 0 {
		return
	}
	had, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, t.Key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read the ticket's branch and pull request", "ticket", t.Key, "err", err)
		}
		return
	}
	t.Branch, t.PR, t.Attempts = had.Branch, had.PR, max(t.Attempts, had.Attempts)
}
