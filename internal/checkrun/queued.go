package checkrun

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// EventQueued says a request's in-stack check began or ended waiting in the
// conductor's check queue for room on its machine. The wait is no part of
// the check's timeout, so whoever waits on the request's result moves its
// deadline on while the check waits.
const EventQueued = "check_queued"

// Queued is a request's check starting (Waiting) or ending a wait for room.
type Queued struct {
	Request int64     `json:"request"`
	Name    string    `json:"name"`
	Waiting bool      `json:"waiting"`
	At      time.Time `json:"at"`
}

// queueWaited is how long request id's check has waited in the check
// queue up to now, every wait of a repeated check counted.
func queueWaited(ctx context.Context, st Lister, runID int64, key string, id int64, now time.Time) (time.Duration, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventQueued)
	if err != nil {
		return 0, fmt.Errorf("read %s's queued checks: %w", key, err)
	}
	var waited time.Duration
	var since *time.Time
	for _, e := range evs {
		var q Queued
		if json.Unmarshal([]byte(e.Body), &q) != nil || q.Request != id {
			continue
		}
		switch {
		case q.Waiting:
			since = &q.At
		case since != nil:
			waited += q.At.Sub(*since)
			since = nil
		}
	}
	if since != nil {
		waited += now.Sub(*since)
	}
	return waited, nil
}

// Queuing reports whether request id's check waits in the check queue now:
// its newest queued event says it waits.
func Queuing(ctx context.Context, st Lister, runID int64, key string, id int64) (bool, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventQueued)
	if err != nil {
		return false, fmt.Errorf("read %s's queued checks: %w", key, err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		var q Queued
		if json.Unmarshal([]byte(evs[i].Body), &q) == nil && q.Request == id {
			return q.Waiting, nil
		}
	}
	return false, nil
}
