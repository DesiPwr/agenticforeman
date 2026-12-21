package scheduler

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// trackerCatchUp is how long a blocker merged in another run keeps a run
// open for the tracker to stop listing it as a blocker.
const trackerCatchUp = 10 * time.Minute

// blockerRun is the other run that may still merge the blocker key, 0 when
// none can: one where its pull request is open, which a person may merge
// whether that run runs or not, or one still running where it is not yet
// merged, closed or dropped. Without it a run ends at once when its ticket
// waits on a blocker another run is building.
func (s *Scheduler) blockerRun(ctx context.Context, key string) int64 {
	t, err := s.d.Store.LatestTicketInAnotherRun(ctx, s.cfg.RunID, key)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("read where a blocker is built", "blocker", key, "err", err)
		}
		return 0
	}
	switch t.State {
	case StateDone:
		// Merged there: the tracker lists the waiting ticket ready once
		// that run moves the blocker to done, a moment later.
		if s.cfg.Clock().Sub(t.UpdatedAt) < trackerCatchUp {
			return t.RunID
		}
		return 0
	case StateClosed, StateDropped:
		return 0
	case StateReview:
		if t.PR != 0 {
			return t.RunID
		}
	}
	r, err := s.d.Store.GetRun(ctx, t.RunID)
	if err != nil {
		s.log.Warn("read the run a blocker is built in", "blocker", key, "run", t.RunID, "err", err)
		return 0
	}
	if r.State != store.RunRunning {
		return 0
	}
	return t.RunID
}

// outsideRun is what blockerWaits puts after a blocker that is not one of
// the run's tickets and that no other run may still merge.
const outsideRun = " (outside this run)"

// blockerWaits is why a ticket waits for its blockers by: each one another
// run may still merge named with that run, "waits for T-2 (run 24) to
// merge", or the plain blocker wait when none is, naming each blocker
// outside the run as such.
func (s *Scheduler) blockerWaits(ctx context.Context, by []string) string {
	named, outside, elsewhere := make([]string, len(by)), make([]string, len(by)), false
	for i, b := range by {
		named[i], outside[i] = b, b
		if run := s.blockerRun(ctx, b); run != 0 {
			named[i], elsewhere = fmt.Sprintf("%s (run %d)", b, run), true
		} else if !s.planned(b) {
			outside[i] = b + outsideRun
		}
	}
	if !elsewhere {
		return BlockerWaitText(outside)
	}
	return leaseWaitsFor + strings.Join(named, ", ") + mergeWaitSuffix
}

// planned reports whether key is one of the run's planned tickets.
func (s *Scheduler) planned(key string) bool {
	p := s.planNow()
	return p != nil && p.Planned(key)
}

// runNamed is the " (run 24)" blockerWaits puts after a blocker.
var runNamed = regexp.MustCompile(` \(run \d+\)$`)

// waitsInOtherRuns reads back the blockers blockerWaits named with their
// runs; none for any other wait.
func waitsInOtherRuns(waits string) []string {
	rest, ok := strings.CutPrefix(waits, leaseWaitsFor)
	if !ok {
		return nil
	}
	if rest, ok = strings.CutSuffix(rest, mergeWaitSuffix); !ok || !strings.Contains(rest, " (run ") {
		return nil
	}
	keys := strings.Split(rest, ", ")
	for i, k := range keys {
		keys[i] = runNamed.ReplaceAllString(k, "")
	}
	return keys
}

// waitsOnBlockers runs as the run would end: a ticket of the run waiting
// on a blocker keeps it open, polling the tracker, so the next listing
// starts it once the blocker is done. Only a person's wait ends a run
// on blockers outside them. A blocker that is one of the run's tickets not
// yet merged, closed or dropped decides for itself: it keeps the run open
// while it moves, and its waiting ticket waits for the same person when it
// is held. A run with no plan, which names none of its tickets, waits only
// on a blocker another run may still merge.
func (s *Scheduler) waitsOnBlockers(ctx context.Context, l *loop) bool {
	if l.stopErr != nil {
		return false
	}
	for key, by := range l.blockers {
		if l.seen[key] || l.inflight[key] || l.dropped[key] {
			continue
		}
		if _, held := s.planHold(key); held {
			continue
		}
		for _, b := range by {
			if s.keepsOpen(ctx, l, b) {
				return true
			}
		}
	}
	return false
}

// keepsOpen reports whether a ticket waiting on blocker b keeps the run
// open, as waitsOnBlockers says.
func (s *Scheduler) keepsOpen(ctx context.Context, l *loop, b string) bool {
	if s.planNow() == nil {
		return s.blockerRun(ctx, b) != 0
	}
	return !s.planned(b) || l.merged[b] || l.closed[b] || l.dropped[b]
}
