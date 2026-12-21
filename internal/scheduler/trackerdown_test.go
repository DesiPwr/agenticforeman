package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The tracker's list timed out twice during a short
// outage and the run ended, its queued ticket left until a person noticed.
// A tracker that times out twice and then answers is ridden out: the run
// carries on and its tickets still start.
func TestTrackerTimingOutTwiceIsRiddenOut(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.listErr = errors.New("command tracker list_ready: timed out after 30s")
	r.tracker.failNext = 2
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v, want the run to carry on past the tracker's timeouts", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want done: its build still starts", got)
	}
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, EventTrackerWaiting, EventTrackerBack)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[0].Kind != EventTrackerWaiting || evs[1].Kind != EventTrackerWaiting || evs[2].Kind != EventTrackerBack {
		t.Fatalf("tracker events = %v, want two waits then back", kinds(evs))
	}
	w, waiting, err := TrackerWaitOf(evs[:2])
	if err != nil || !waiting {
		t.Fatalf("TrackerWaitOf(waits) = %+v, %v, %v; want waiting", w, waiting, err)
	}
	if w.Error != "command tracker list_ready: timed out after 30s" || w.Tries != 2 || w.NextTry.IsZero() || w.Since.IsZero() || w.NextTry.Before(w.Since) {
		t.Errorf("wait = %+v, want the last error, two tries and when it next tries", w)
	}
	if _, waiting, err := TrackerWaitOf(evs); err != nil || waiting {
		t.Errorf("TrackerWaitOf(all) waiting = %v, %v; want not once the tracker is back", waiting, err)
	}
}

// While the tracker fails, the run keeps polling its pull requests: one a
// person merges meanwhile is done, and the run does not end until the
// tracker answers again.
func TestTrackerDownKeepsPollingPullRequests(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.tracker.failLists(errors.New("linear down"))
	n, _ := r.shipper.prOf("DEV-1")
	r.shipper.mu.Lock()
	r.shipper.merged[n] = true
	r.shipper.mu.Unlock()
	waitFor(t, "DEV-1 done while the tracker is down", func() bool { return r.ticket(t, "DEV-1").State == StateDone })
	passes(t, r, 3)
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) while the tracker was down", err)
	default:
	}
	r.tracker.failLists(nil)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A tracker still failing after the grace stops the run, with the error
// saying so, rather than retrying for ever.
func TestTrackerDownPastTheGraceStopsTheRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.trackerGrace = 50 * time.Millisecond
	r.tracker.failLists(errors.New("linear down"))
	err := finish(t, runAsync(context.Background(), r.scheduler(t, 1)))
	if !errors.Is(err, ErrTrackerDown) {
		t.Fatalf("Run err = %v, want ErrTrackerDown", err)
	}
	// The first failure starts the grace, so only a later try can stop the
	// run: the tracker was listed at least twice.
	r.tracker.mu.Lock()
	lists := r.tracker.lists
	r.tracker.mu.Unlock()
	if lists < 2 {
		t.Errorf("tracker listed %d times, want it retried before stopping", lists)
	}
}

// A run the tracker stopped, then continued (afm run --continue, or a
// server restart during an outage), is the same run: its new start does
// not show the earlier start's wait on the tracker, which nothing else
// would close while the tracker answers.
func TestAContinuedRunDoesNotWaitOnTheTracker(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.trackerGrace = 50 * time.Millisecond
	r.tracker.failLists(errors.New("linear down"))
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); !errors.Is(err, ErrTrackerDown) {
		t.Fatalf("first start: Run err = %v, want ErrTrackerDown", err)
	}
	waiting := func() bool {
		evs, err := r.store.ListKindEvents(context.Background(), r.runID, EventTrackerWaiting, EventTrackerBack)
		if err != nil {
			t.Fatal(err)
		}
		_, w, err := TrackerWaitOf(evs)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	if !waiting() {
		t.Fatal("the stopped start left no wait on the tracker; the test proves nothing")
	}

	r.tracker.failLists(nil)
	r.builder.hold = true
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, r.scheduler(t, 1))
	started(t, r)
	if waiting() {
		t.Error("the continued run shows the earlier start's wait on the tracker while it builds")
	}
	cancel()
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Errorf("continued start: Run err = %v, want context.Canceled", err)
	}
}

func TestTrackerRetryBacksOff(t *testing.T) {
	t.Parallel()
	poll := 30 * time.Second
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	for i, w := range want {
		if got := trackerBackoff(poll, i+1); got != w {
			t.Errorf("trackerBackoff(%v, %d) = %v, want %v", poll, i+1, got, w)
		}
	}
}

func TestTrackerWaitOfNone(t *testing.T) {
	t.Parallel()
	if _, waiting, err := TrackerWaitOf(nil); err != nil || waiting {
		t.Errorf("TrackerWaitOf(nil) = %v, %v; want not waiting", waiting, err)
	}
	if _, _, err := TrackerWaitOf([]store.Event{{Kind: EventTrackerWaiting, Body: "{"}}); err == nil {
		t.Error("TrackerWaitOf(bad body) succeeded, want an error")
	}
}

func kinds(evs []store.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}
