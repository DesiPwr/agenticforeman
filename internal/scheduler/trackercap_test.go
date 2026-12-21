package scheduler

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// floodTracker files every question it is asked to as a new ticket.
type floodTracker struct {
	*fakeTracker
	mu    sync.Mutex
	filed int
}

func (f *floodTracker) FileQuestion(context.Context, tracker.Question) (tracker.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filed++
	return tracker.Ticket{Key: fmt.Sprintf("XY-%d", 4000+f.filed)}, nil
}

func (f *floodTracker) Link(context.Context, string, string, tracker.LinkKind) error { return nil }

func (f *floodTracker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.filed
}

func countKind(t *testing.T, r *rig, kind string) int {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, kind)
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

// TestTheHourlyCapStopsAFlood: a run never files more than
// TrackerFilingCap tickets in an hour. It stops, says so once, and files
// again only once a person clears it.
func TestTheHourlyCapStopsAFlood(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-137", "DEV-138")
	for range TrackerFilingCap + 2 {
		fileHold(t, r)
	}
	ft := &floodTracker{fakeTracker: r.tracker}
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ft, r.store
	// Product decisions stay in the inbox by default; the pack
	// sends them to the tracker here so there is a flood to cap.
	s.cfg.DecisionsInTracker = []string{store.PersonDecisionProduct}
	for range 3 {
		s.syncDecisions(ctx)
	}
	if n := ft.count(); n != TrackerFilingCap {
		t.Fatalf("filed %d tickets, want the cap of %d", n, TrackerFilingCap)
	}
	if n := countKind(t, r, EventTrackerFilingStopped); n != 1 {
		t.Fatalf("%d %s events, want one: stopping is said once", n, EventTrackerFilingStopped)
	}
	if n := countKind(t, r, EventTrackerFiled); n != TrackerFilingCap {
		t.Errorf("%d %s events, want one per ticket", n, EventTrackerFiled)
	}
	if _, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventTrackerFilingCleared, Subject: TrackerFilingSubject,
		Body: `{"by":"naresh","reason":"checked the tickets"}`}); err != nil {
		t.Fatal(err)
	}
	s.syncDecisions(ctx)
	if n := ft.count(); n != TrackerFilingCap+2 {
		t.Errorf("filed %d tickets after a person cleared the stop, want %d", n, TrackerFilingCap+2)
	}
}

func TestTrackerFilingState(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 13, 27, 0, 0, time.UTC)
	ev := func(kind string, ago time.Duration) store.Event {
		return store.Event{Kind: kind, CreatedAt: now.Add(-ago)}
	}
	tests := []struct {
		name    string
		evs     []store.Event
		filed   int
		stopped bool
	}{
		{name: "none", filed: 0},
		{name: "only the last hour counts", evs: []store.Event{ev(EventTrackerFiled, 2*time.Hour), ev(EventTrackerFiled, 30*time.Minute)}, filed: 1},
		{name: "stopped", evs: []store.Event{ev(EventTrackerFiled, 10*time.Minute), ev(EventTrackerFilingStopped, 5*time.Minute)}, filed: 1, stopped: true},
		{name: "stopped long ago still holds", evs: []store.Event{ev(EventTrackerFilingStopped, 48*time.Hour)}, stopped: true},
		{name: "cleared starts the count anew", evs: []store.Event{ev(EventTrackerFiled, 20*time.Minute),
			ev(EventTrackerFilingStopped, 15*time.Minute), ev(EventTrackerFilingCleared, 10*time.Minute), ev(EventTrackerFiled, 5*time.Minute)}, filed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TrackerFilingState(tt.evs, now)
			if got.Filed != tt.filed || got.Stopped != tt.stopped {
				t.Errorf("TrackerFilingState = %+v, want filed %d, stopped %v", got, tt.filed, tt.stopped)
			}
		})
	}
}
