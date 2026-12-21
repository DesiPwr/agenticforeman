package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A run rides out a tracker whose ready listing fails. A run once
// ended when the tracker timed out twice during a short network outage,
// and its queued ticket sat in a stopped run for hours.
// Each failed listing is recorded as a wait on the tracker, with its error
// and when the run next tries, and the run's return to listing as back.
const (
	EventTrackerWaiting = "tracker_waiting"
	EventTrackerBack    = "tracker_back"
)

// trackerSubject is the subject of the run's tracker events.
const trackerSubject = "run"

// DefaultTrackerGrace is how long a run rides out a failing tracker before
// it stops: long enough for a network outage to pass.
const DefaultTrackerGrace = 15 * time.Minute

// ErrTrackerDown is why a run stopped: its tracker still failed after the
// grace. The run is stopped, not ended, so afm run --continue takes it up.
var ErrTrackerDown = errors.New("the tracker kept failing")

// errTrackerRetrying is a failed or skipped listing within the grace: the
// run goes on and lists again at the next try.
var errTrackerRetrying = errors.New("waiting to read the tracker again")

// TrackerWait is a run waiting on its tracker: the last error, since when
// its listing has failed, how many tries failed and when it next tries.
type TrackerWait struct {
	Error   string    `json:"error"`
	Since   time.Time `json:"since"`
	NextTry time.Time `json:"next_try"`
	Tries   int       `json:"tries"`
}

// TrackerWaitOf reads a run's tracker events, oldest first, for whether
// it waits on its tracker now: the newest says.
func TrackerWaitOf(evs []store.Event) (TrackerWait, bool, error) {
	if len(evs) == 0 {
		return TrackerWait{}, false, nil
	}
	last := evs[len(evs)-1]
	if last.Kind != EventTrackerWaiting {
		return TrackerWait{}, false, nil
	}
	var w TrackerWait
	if err := json.Unmarshal([]byte(last.Body), &w); err != nil {
		return TrackerWait{}, false, fmt.Errorf("read the run's wait on the tracker: %w", err)
	}
	return w, true, nil
}

// trackerBackoff is how long the run waits after tries failed listings
// before it lists again: one poll, doubling, at most ten polls.
func trackerBackoff(poll time.Duration, tries int) time.Duration {
	wait := poll
	for i := 1; i < tries && wait < 10*poll; i++ {
		wait *= 2
	}
	return min(wait, 10*poll)
}

// trackerDue reports whether the run may list the tracker now: always,
// but while it waits on a failing tracker, until its next try.
func (s *Scheduler) trackerDue(l *loop) bool {
	return l.outage == nil || !s.cfg.Clock().Before(l.outage.NextTry)
}

// trackerFailed records a failed listing and says what it means for the
// run: within the grace an error wrapping errTrackerRetrying, so the run
// goes on and tries again after a backoff; past it ErrTrackerDown.
func (s *Scheduler) trackerFailed(ctx context.Context, l *loop, err error) error {
	now := s.cfg.Clock()
	if l.outage == nil {
		l.outage = &TrackerWait{Since: now}
	}
	o := l.outage
	o.Tries++
	o.Error = err.Error()
	o.NextTry = now.Add(trackerBackoff(s.cfg.PollInterval, o.Tries))
	grace := s.trackerGrace()
	if now.Sub(o.Since) >= grace {
		s.log.Error("the tracker still fails; the run stops", "since", o.Since, "tries", o.Tries, "err", err)
		return fmt.Errorf("list ready tickets: %w for %s: %w", ErrTrackerDown, grace, err)
	}
	s.trackerEvent(ctx, EventTrackerWaiting, *o)
	s.log.Warn("waiting on the tracker", "since", o.Since, "tries", o.Tries, "next_try", o.NextTry, "err", err)
	return fmt.Errorf("list ready tickets: %w: %w", errTrackerRetrying, err)
}

// trackerBack ends a wait on the tracker once a listing answers.
func (s *Scheduler) trackerBack(ctx context.Context, l *loop) {
	if l.outage == nil {
		return
	}
	s.trackerEvent(ctx, EventTrackerBack, *l.outage)
	s.log.Info("the tracker answers again", "since", l.outage.Since, "tries", l.outage.Tries)
	l.outage = nil
}

// closeEarlierWait closes a wait on the tracker an earlier start of this
// run left open, as the run starts: one the tracker stopped, continued
// with afm run --continue, or one a server restart cut off mid-outage.
// This start's loop knows no outage, so its first good listing would not
// close it, and the run would show the old error and a past next try.
func (s *Scheduler) closeEarlierWait(ctx context.Context) {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventTrackerWaiting, EventTrackerBack)
	if err != nil {
		s.log.Warn("read whether an earlier start waited on the tracker", "err", err)
		return
	}
	w, waiting, err := TrackerWaitOf(evs)
	if err != nil {
		s.log.Warn("read the earlier start's wait on the tracker", "err", err)
	}
	if waiting || err != nil {
		s.trackerEvent(ctx, EventTrackerBack, w)
	}
}

// ridingOutTracker reports whether the run waits on a failing tracker and
// has not stopped: it does not end while it does.
func (l *loop) ridingOutTracker() bool {
	return l.outage != nil && l.stopErr == nil
}

func (s *Scheduler) trackerGrace() time.Duration {
	if s.cfg.TrackerGrace > 0 {
		return s.cfg.TrackerGrace
	}
	return DefaultTrackerGrace
}

func (s *Scheduler) trackerEvent(ctx context.Context, kind string, w TrackerWait) {
	body, err := json.Marshal(w)
	if err != nil {
		s.log.Warn("record the wait on the tracker", "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: kind, Subject: trackerSubject, Body: string(body)})
}
