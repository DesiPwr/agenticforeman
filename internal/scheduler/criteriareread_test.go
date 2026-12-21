package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
)

// failGets makes Get fail with err, or read again when err is nil.
func (f *fakeTracker) failGets(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getErr = err
}

// The gate reads the criteria from the tracker before
// QA and again before review; the change is recorded once, and a read that
// finds nothing new gives no note.
func TestTheGateRereadsTheCriteriaBeforeQA(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	var criteria, note string
	r.gate.judge = func(in review.Input, _ int) review.Outcome {
		r.tracker.reword("Do it.\n\n" + newCriteria)
		criteria = "no Reread"
		if in.Reread != nil {
			in.Reread(context.Background())
			criteria, note = in.Reread(context.Background())
		}
		return review.Outcome{Passed: true}
	}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if criteria != "* The API returns the totals" || note != "" {
		t.Errorf("second Reread gave %q with note %q, want the current criteria and no note", criteria, note)
	}
	evs := changedEvents(t, r)
	if len(evs) != 1 || !strings.Contains(evs[0].Diff, "- The screen shows the totals") {
		t.Fatalf("criteria changed events = %+v, want one with the diff", evs)
	}
}

// The read that sees the change gives the builder's note with the new list.
func TestTheGateRereadGivesTheBuilderTheChange(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	var criteria, note string
	r.gate.judge = func(in review.Input, _ int) review.Outcome {
		r.tracker.reword("Do it.\n\n" + newCriteria)
		criteria = "no Reread"
		if in.Reread != nil {
			criteria, note = in.Reread(context.Background())
		}
		return review.Outcome{Passed: true}
	}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if criteria != "* The API returns the totals" {
		t.Errorf("Reread gave %q, want the current criteria", criteria)
	}
	for _, want := range []string{"criteria changed in the tracker", "- The screen shows the totals", "* The API returns the totals"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q:\n%s", want, note)
		}
	}
}

// A tracker that cannot be read before QA leaves the criteria last read in
// place, and the log says why.
func TestAnUnreadableTrackerKeepsTheLastCriteria(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	var criteria, note string
	r.gate.judge = func(in review.Input, _ int) review.Outcome {
		r.tracker.reword("Do it.\n\n" + newCriteria)
		r.tracker.failGets(errors.New("tracker down"))
		defer r.tracker.failGets(nil)
		criteria = "no Reread"
		if in.Reread != nil {
			criteria, note = in.Reread(context.Background())
		}
		return review.Outcome{Passed: true}
	}
	s := r.scheduler(t, 1)
	var logs lockedBuffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if criteria != "* The screen shows the totals\n* The API returns the totals" || note != "" {
		t.Errorf("Reread gave %q with note %q, want the criteria last read and no note", criteria, note)
	}
	if got := logs.lines("keeps those read last"); len(got) == 0 || !strings.Contains(got[0], "tracker down") {
		t.Errorf("log does not say why the criteria were kept: %q", got)
	}
}

// The push reads the ticket again, so a change after the review is
// recorded and the pull request carries the current ticket.
func TestThePushRereadsTheCriteria(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	r.gate.judge = func(review.Input, int) review.Outcome {
		r.tracker.reword("Do it.\n\n" + newCriteria)
		return review.Outcome{Passed: true}
	}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if evs := changedEvents(t, r); len(evs) != 1 || !strings.Contains(evs[0].Diff, "- The screen shows the totals") {
		t.Fatalf("criteria changed events = %+v, want the push to record the change", evs)
	}
}
