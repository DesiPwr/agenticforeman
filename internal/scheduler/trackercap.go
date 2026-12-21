package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// TrackerFilingCap is how many tickets a run files in the tracker in an
// hour. Filing one more stops its filing until a person clears it: no
// ordinary run comes near it, though a runaway one has filed hundreds in a
// few hours.
const TrackerFilingCap = 10

// trackerFilingWindow is the time TrackerFilingCap counts over.
const trackerFilingWindow = time.Hour

// Events of a run's tracker filing, each under TrackerFilingSubject: a
// ticket filed (its key in the body), filing stopped at the cap, and a
// person clearing the stop.
const (
	EventTrackerFiled         = "tracker_ticket_filed"
	EventTrackerFilingStopped = "tracker_filing_stopped"
	EventTrackerFilingCleared = "tracker_filing_cleared"
	TrackerFilingSubject      = "tracker-filing"
)

// TrackerFilingKinds are the events TrackerFilingState reads.
var TrackerFilingKinds = []string{EventTrackerFiled, EventTrackerFilingStopped, EventTrackerFilingCleared}

// errFilingStopped is returned, wrapped, by a filing the cap refused.
var errFilingStopped = errors.New("tracker filing is stopped at the hourly cap until a person clears it")

// FilingState is a run's tracker filing: the tickets filed in the last
// hour since a person last cleared a stop, and whether filing is stopped,
// since when.
type FilingState struct {
	Filed     int
	Stopped   bool
	StoppedAt time.Time
}

// TrackerFilingState reads a run's filing events, oldest first, as of now.
func TrackerFilingState(evs []store.Event, now time.Time) FilingState {
	var st FilingState
	since := now.Add(-trackerFilingWindow)
	for _, e := range evs {
		switch e.Kind {
		case EventTrackerFilingCleared:
			st = FilingState{}
			since = later(since, e.CreatedAt)
		case EventTrackerFilingStopped:
			if !st.Stopped {
				st.Stopped, st.StoppedAt = true, e.CreatedAt
			}
		case EventTrackerFiled:
			if e.CreatedAt.After(since) {
				st.Filed++
			}
		}
	}
	return st
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// filingAllowance is the run's allowance to file tickets now: a function
// that grants one ticket at a time, false once the cap is reached, and
// whether filing is stopped already. A store that cannot be read stops
// nothing new but grants nothing either, until it can be read.
func (s *Scheduler) filingAllowance(ctx context.Context) (allow func() bool, stopped bool) {
	evs, err := s.d.Decisions.ListKindEvents(ctx, s.cfg.RunID, TrackerFilingKinds...)
	if err != nil {
		s.log.Warn("read the run's tracker filings; nothing is filed until they can be read", "err", err)
		return func() bool { return false }, true
	}
	st := TrackerFilingState(evs, s.cfg.Clock())
	left := TrackerFilingCap - st.Filed
	return func() bool {
		left--
		return left >= 0
	}, st.Stopped
}

// filed records a ticket the run filed in the tracker, counted by the cap.
func (s *Scheduler) filed(ctx context.Context, key string) {
	s.appendEvent(ctx, store.Event{Kind: EventTrackerFiled, Subject: TrackerFilingSubject, Body: fmt.Sprintf(`{"key":%q}`, key)})
}

// stopFiling records that the run stopped filing at the cap, and logs it.
// It runs once: a stopped run asks nothing more of the cap until cleared.
func (s *Scheduler) stopFiling(ctx context.Context) {
	msg := fmt.Sprintf("filed %d tickets in the tracker within an hour; afm files no more for this run until a person clears it in the inbox", TrackerFilingCap)
	s.log.Warn("tracker filing stopped", "cap", TrackerFilingCap, "why", msg)
	s.appendEvent(ctx, store.Event{Kind: EventTrackerFilingStopped, Subject: TrackerFilingSubject, Body: fmt.Sprintf(`{"reason":%q}`, msg)})
}

// allowOne asks the run's cap for one ticket, stopping filing when it is
// reached; a refusal wraps errFilingStopped.
func (s *Scheduler) allowOne(ctx context.Context) error {
	allow, stopped := s.filingAllowance(ctx)
	if stopped {
		return errFilingStopped
	}
	if !allow() {
		s.stopFiling(ctx)
		return errFilingStopped
	}
	return nil
}
