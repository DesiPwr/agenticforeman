package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// turnEndedWait is how long a ticket whose builder ended its turn may go
// without its next step (checks, QA, review, push) before afm logs it and
// moves it on or holds it with a reason, never leaving it building with
// no reason.
const turnEndedWait = 10 * time.Minute

// endedTurnSummary is the summary of a continued builder's turn afm did
// not see end, as its report reached nobody.
const endedTurnSummary = "afm restarted while this ticket was building; its builder session went on and ended its turn, " +
	"so afm took the ticket on to its checks, QA, review and push."

// endedTurn reports whether b, a builder an earlier afm left, has ended its
// turn: the Stop hook let it stop after its record began. Its record then
// says it runs only because the afm that took it is gone and never freed
// it, so the record is freed, any process of it still in the worktree is
// stopped, and a ticket continuing from that session goes on to its checks
func (s *Scheduler) endedTurn(ctx context.Context, l *loop, b store.Builder) bool {
	if b.RunID != s.cfg.RunID && conductorAlive(b.Conductor) {
		return false
	}
	at, ok := s.letStopAt(ctx, b.RunID, b.TicketKey)
	if !ok || at.Before(b.StartedAt) {
		return false
	}
	if live, err := s.procs().InDir(ctx, b.PID, b.Dir); err == nil && live {
		if err := s.procs().Stop(ctx, b.PID, strayGrace); err != nil {
			s.log.Error("could not stop a builder that ended its turn; its ticket waits", "ticket", b.TicketKey,
				"pid", b.PID, "session", b.Session, "err", err)
			return false
		}
	}
	if err := s.d.Builders.ReleaseBuilder(ctx, b.TicketKey, b.Holder); err != nil {
		s.log.Warn("free the record of a builder that ended its turn", "ticket", b.TicketKey, "err", err)
		return false
	}
	if c := l.continuing[b.TicketKey]; c != nil && (c.session == "" || c.session == b.Session) {
		c.session, c.ended = b.Session, true
	}
	s.log.Info("the builder afm continued after a restart ended its turn; the ticket goes on to its checks",
		"ticket", b.TicketKey, "session", b.Session, "run", b.RunID, "ended_at", at)
	return true
}

// letStopAt is when the Stop hook last let the ticket's builder end its
// turn in run, and whether it ever did.
func (s *Scheduler) letStopAt(ctx context.Context, runID int64, key string) (time.Time, bool) {
	evs, err := s.d.Store.ListSubjectEvents(ctx, runID, hub.BuilderName(key), hub.EventStopAllowed)
	if err != nil {
		s.log.Warn("read when the builder last ended its turn", "ticket", key, "err", err)
		return time.Time{}, false
	}
	if len(evs) == 0 {
		return time.Time{}, false
	}
	return evs[len(evs)-1].CreatedAt, true
}

// endedTurnResult is the turn of a continued session that ended its turn
// with no afm to see it: the ticket goes on from it to its checks as from
// any builder's turn, and its session is the one later turns resume.
func (j *job) endedTurnResult(ctx context.Context, b continuedBody) runtime.Result {
	c := j.carried
	b.Session = c.session
	j.continuedEvent(ctx, b)
	j.session = c.session
	if err := j.s.d.Store.SaveSession(ctx, store.Session{ID: j.session, RunID: j.s.cfg.RunID, TicketKey: j.t.Key,
		Role: "builder", Runtime: j.s.cfg.Runtime}); err != nil {
		j.s.log.Warn("record session", "ticket", j.t.Key, "err", err)
	}
	return runtime.Result{SessionID: c.session, Report: &runtime.Report{Status: "done", Summary: endedTurnSummary}}
}

// turnMarks are when each ticket's builder last ended its turn in a build
// that has not yet taken its next step. Builds set and clear them while
// Run's goroutine reads them, so they are guarded.
type turnMarks struct {
	at     map[string]time.Time
	warned map[string]bool
}

// turnEnded marks that the ticket's builder ended its turn, done, and its
// build goes on to its next step.
func (s *Scheduler) turnEnded(key string) {
	s.marksMu.Lock()
	defer s.marksMu.Unlock()
	s.marks.at[key] = s.cfg.Clock()
	delete(s.marks.warned, key)
}

// nextStep clears the ticket's mark: its build took its next step, or
// ended.
func (s *Scheduler) nextStep(key string) {
	s.marksMu.Lock()
	defer s.marksMu.Unlock()
	delete(s.marks.at, key)
	delete(s.marks.warned, key)
}

// overdue lists the tickets whose builder ended its turn turnEndedWait or
// more ago with no next step since, each once, with when it ended.
func (s *Scheduler) overdue() map[string]time.Time {
	s.marksMu.Lock()
	defer s.marksMu.Unlock()
	now := s.cfg.Clock()
	out := map[string]time.Time{}
	for key, at := range s.marks.at {
		if !s.marks.warned[key] && now.Sub(at) >= turnEndedWait {
			s.marks.warned[key] = true
			out[key] = at
		}
	}
	return out
}

// watchEndedTurns logs each ticket whose builder ended its turn
// turnEndedWait ago with no next step since. One this run is building is
// given the reason, so it never shows building with none. One continued
// from before a restart whose session ended its turn after it, and never
// started again, is held with the reason for a person to resume.
func (s *Scheduler) watchEndedTurns(ctx context.Context, l *loop) {
	overdue := s.overdue()
	for _, key := range slices.Sorted(maps.Keys(overdue)) {
		if !l.inflight[key] {
			s.nextStep(key)
			continue
		}
		why := fmt.Sprintf("its builder ended its turn at %s and nothing has followed for %s", overdue[key].Format(time.TimeOnly), turnEndedWait)
		s.log.Warn("a builder's turn ended with no next step", "ticket", key, "reason", why)
		if err := s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), s.cfg.RunID, key, why); err != nil {
			s.log.Warn("record why the ticket waits", "ticket", key, "err", err)
		}
	}
	s.holdEndedContinued(ctx, l)
}

// holdEndedContinued holds each ticket afm continued after a restart whose
// session ended its turn turnEndedWait ago, while the ticket has still not
// started again here, as the tracker never listed it ready: nothing else
// would move it on. It judges only tickets nothing has touched since the
// restart (restartLeft): one held, resumed, queued for a builder or
// started since is the run's to move on, and a session's stop before then
// is not this ticket's to answer for.
func (s *Scheduler) holdEndedContinued(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.restartLeft)) {
		c := l.continuing[key]
		if c == nil || l.inflight[key] || l.seen[key] || c.session == "" {
			continue
		}
		at, ok := s.letStopAt(ctx, s.cfg.RunID, key)
		if !ok || at.Before(l.restartLeft[key]) || at.Before(l.began) || s.cfg.Clock().Sub(at) < turnEndedWait || s.builderRunning(ctx, key) {
			continue
		}
		why := endedContinuedWhy(c.session, at, s.sessionFromBefore(ctx, l, c))
		delete(l.continuing, key)
		l.keepHeld(key)
		s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: why, Branch: c.branch, PR: c.pr, Attempts: max(c.attempt, 1)})
		s.appendEvent(ctx, store.Event{Kind: EventTicketState, Subject: key, Body: StateHeld})
		s.log.Warn("a builder's turn ended with no next step", "ticket", key, "reason", why)
	}
}

// builderRunning reports whether the store records a builder running for
// the ticket, or cannot say.
func (s *Scheduler) builderRunning(ctx context.Context, key string) bool {
	if s.d.Builders == nil {
		return false
	}
	_, err := s.d.Builders.GetBuilder(ctx, key)
	return !errors.Is(err, store.ErrNotFound)
}

// leftByRestart marks each key, continued from what the run left when it
// last stopped, as one nothing in this start has touched yet.
func (l *loop) leftByRestart(keys map[string]bool) {
	for key := range keys {
		l.restartLeft[key] = l.began
	}
}

// touched records that this start did something with the ticket: held it,
// resumed it, queued it for a builder or started it. Its work may still
// be carried (continuing), but it is no longer a ticket left by a restart
// that only holdEndedContinued would move on.
func (l *loop) touched(key string) {
	delete(l.restartLeft, key)
}

// sessionFromBefore reports whether the builder session c carries started
// before this start, as far as the store can say.
func (s *Scheduler) sessionFromBefore(ctx context.Context, l *loop, c *carried) bool {
	all, err := s.d.Store.ListSessions(ctx, c.run)
	if err != nil {
		s.log.Warn("read when the continued builder session started", "session", c.session, "run", c.run, "err", err)
		return false
	}
	i := slices.IndexFunc(all, func(sess store.Session) bool { return sess.ID == c.session })
	return i >= 0 && all[i].CreatedAt.Before(l.began)
}

// endedContinuedWhy is why holdEndedContinued holds a ticket whose session
// ended its turn at at; it says afm restarted only when the session is
// older than this start.
func endedContinuedWhy(session string, at time.Time, fromBefore bool) string {
	after := ""
	if fromBefore {
		after = " after afm restarted"
	}
	return fmt.Sprintf("its builder session %s ended its turn at %s%s, and the ticket was not listed ready "+
		"to go on to its checks for %s; resume it to build it again", session, at.Format(time.TimeOnly), after, turnEndedWait)
}
