package scheduler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// maxMoveTries is how often afm tries to move a merged ticket to the
// after-merge state before it leaves the move to a person. A move that
// kept failing on read-back would otherwise be tried on every poll,
// writing to the tracker each time.
const maxMoveTries = 5

// moveBackoffCap is the longest wait between two tries.
const moveBackoffCap = time.Hour

// unmovedMerge is a merged ticket whose tracker move failed: tries so far,
// and when the next is due.
type unmovedMerge struct {
	u     ship.Unmoved
	tries int
	next  time.Time
}

// noteUnmoved keeps a merged ticket whose move failed, to try again later.
// The ticket is done all the same; only its tracker status lags. It is
// logged once here, not on each try.
func (s *Scheduler) noteUnmoved(l *loop, u ship.Unmoved) {
	if _, ok := l.unmoved[u.Key]; ok {
		return
	}
	l.unmoved[u.Key] = &unmovedMerge{u: u, tries: 1, next: s.cfg.Clock().Add(s.moveBackoff(1))}
	s.log.Warn("move the merged ticket in the tracker; afm tries again, less often", "ticket", u.Key, "err", u.Err)
}

// moveBackoff is the wait after the nth failed try: twice the poll, then
// doubling, up to an hour.
func (s *Scheduler) moveBackoff(n int) time.Duration {
	d := s.cfg.PollInterval
	for range n {
		if d >= moveBackoffCap {
			return moveBackoffCap
		}
		d *= 2
	}
	return min(d, moveBackoffCap)
}

// retryUnmoved tries each due move again. The person is told after the
// second failure, once; after maxMoveTries afm stops trying.
func (s *Scheduler) retryUnmoved(ctx context.Context, l *loop) {
	now := s.cfg.Clock()
	for _, key := range slices.Sorted(maps.Keys(l.unmoved)) {
		m := l.unmoved[key]
		if now.Before(m.next) {
			continue
		}
		err := s.lane(key).Shipper.FinishMerge(ctx, m.u)
		if err == nil {
			delete(l.unmoved, key)
			s.log.Info("moved the merged ticket in the tracker", "ticket", key, "tries", m.tries+1)
			continue
		}
		m.tries++
		m.u.Err = err
		s.log.Debug("move the merged ticket in the tracker", "ticket", key, "tries", m.tries, "err", err)
		if m.tries == 2 {
			s.tellUnmoved(ctx, m)
		}
		if m.tries >= maxMoveTries {
			delete(l.unmoved, key)
			continue
		}
		m.next = now.Add(s.moveBackoff(m.tries))
	}
}

// tellUnmoved puts a merged ticket afm cannot move in the person's inbox.
func (s *Scheduler) tellUnmoved(ctx context.Context, m *unmovedMerge) {
	if s.d.Questions == nil {
		return
	}
	ended := fmt.Sprintf("its pull request #%d merged", m.u.PR)
	if m.u.NoChange {
		ended = "it changed no code, so has no pull request,"
	}
	body := fmt.Sprintf("%s: %s and it is done in this run, but afm could not move it to %s in the tracker "+
		"(tried %d times: %v). afm tries again less often, %d times in all, and never moves it back; move it yourself if it stays.",
		m.u.Key, ended, s.doneState(), m.tries, m.u.Err, maxMoveTries)
	msg := store.Message{RunID: s.cfg.RunID, From: conductor, To: hub.Operator, Kind: store.KindInfo, Body: body}
	if _, err := s.d.Questions.SendMessage(context.WithoutCancel(ctx), msg); err != nil {
		s.log.Warn("tell the person of a merged ticket afm cannot move", "ticket", m.u.Key, "err", err)
	}
}

// doneState names where a merge moves a ticket, for the person.
func (s *Scheduler) doneState() string {
	if s.cfg.DoneState == "" {
		return "its after-merge state"
	}
	return s.cfg.DoneState
}
