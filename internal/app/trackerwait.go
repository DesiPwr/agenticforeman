package app

import (
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// trackerWait is run r waiting on a tracker whose reads fail, as its
// scheduler last recorded it; nil while the tracker answers, and for a run
// not running, which waits on nothing.
func (b *backend) trackerWait(ctx context.Context, r store.Run) (*api.TrackerWait, error) {
	if r.State != store.RunRunning {
		return nil, nil
	}
	evs, err := b.st.ListKindEvents(ctx, r.ID, scheduler.EventTrackerWaiting, scheduler.EventTrackerBack)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	w, waiting, err := scheduler.TrackerWaitOf(evs)
	if err != nil || !waiting {
		return nil, err
	}
	return &api.TrackerWait{Error: w.Error, Since: w.Since, NextTry: w.NextTry, Tries: w.Tries}, nil
}

// trackerText is the status text's line on a run waiting on its tracker,
// empty when it waits on none.
func trackerText(r api.Run) string {
	w := r.TrackerWait
	if w == nil {
		return ""
	}
	return fmt.Sprintf("\nWaiting on the tracker since %s (%d failed %s): %s\nNext try at %s. %s\n",
		clockOf(w.Since), w.Tries, plural(w.Tries, "read", "reads"), w.Error, clockOf(w.NextTry), trackerStopText)
}

// trackerStopText says what comes of a tracker that keeps failing.
var trackerStopText = fmt.Sprintf("If it still fails after %s, the run stops; continue it with afm run --continue.",
	durationWords(scheduler.DefaultTrackerGrace))

// trackerProblem is Home's problem for a run waiting on its tracker.
func trackerProblem(runID int64, w *api.TrackerWait) *api.ActivityProblem {
	return &api.ActivityProblem{Text: fmt.Sprintf("run %d cannot read the tracker: %s", runID, w.Error), At: stamp(w.Since),
		Then: fmt.Sprintf("afm reads the tracker again at %s. %s", clockOf(w.NextTry), trackerStopText), RetryAt: stamp(w.NextTry)}
}

// clockOf is t as a local time of day.
func clockOf(t time.Time) string {
	return t.In(time.Local).Format("15:04:05")
}

func durationWords(d time.Duration) string {
	return fmt.Sprintf("%d minutes", int(d/time.Minute))
}
