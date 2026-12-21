package scheduler

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events a consumer writes while it waits for its producers' pull requests
// to merge: a surface it consumes has no frozen contract, and once they
// merge the base branch shows what they changed. The body is a
// mergeWaitBody.
const (
	EventMergeWaiting = "merge_waiting" // waits for the named producers to merge
	EventMergeCleared = "merge_cleared" // waits for no merge any more: started, held, or waits for a contract
)

// MergeWaitEventKinds are the events MergeWaitState reads.
var MergeWaitEventKinds = []string{EventMergeWaiting, EventMergeCleared}

type mergeWaitBody struct {
	Wait string `json:"wait,omitempty"`
}

// MergeWaitState reads a ticket's merge-wait events, oldest first, and
// returns the merge it waits for, such as "waiting for DEV-1 to merge";
// empty when it waits for none.
func MergeWaitState(evs []store.Event) string {
	wait := ""
	for _, e := range evs {
		switch e.Kind {
		case EventMergeWaiting:
			var b mergeWaitBody
			if json.Unmarshal([]byte(e.Body), &b) == nil {
				wait = b.Wait
			}
		case EventMergeCleared:
			wait = ""
		}
	}
	return wait
}

// The words of a ticket held waiting for others to merge, which the merge
// line reads back.
const (
	mergeWaitPrefix = "waiting for "
	mergeWaitSuffix = " to merge"
)

// MergeWaitText is why a ticket waits for keys to merge, as it is held:
// "waiting for DEV-1, DEV-2 to merge".
func MergeWaitText(keys []string) string {
	return mergeWaitPrefix + strings.Join(keys, ", ") + mergeWaitSuffix
}

// WaitsToMerge are the tickets a held ticket's waits, as MergeWaitText
// wrote them, wait for to merge; none when it waits for anything else.
func WaitsToMerge(waits string) []string {
	keys, ok := strings.CutPrefix(waits, mergeWaitPrefix)
	if !ok {
		return nil
	}
	if keys, ok = strings.CutSuffix(keys, mergeWaitSuffix); !ok || keys == "" {
		return nil
	}
	return strings.Split(keys, ", ")
}

// setMergeWait records the merge a ticket waits for, once per change; empty
// clears a wait it had.
func (s *Scheduler) setMergeWait(ctx context.Context, l *loop, key, wait string) {
	if l.mergeWait[key] == wait {
		return
	}
	kind := EventMergeWaiting
	l.mergeWait[key] = wait
	if wait == "" {
		kind = EventMergeCleared
		delete(l.mergeWait, key)
	}
	body, err := json.Marshal(mergeWaitBody{Wait: wait})
	if err != nil {
		s.log.Warn("encode merge wait", "ticket", key, "err", err)
		return
	}
	s.appendEvent(ctx, store.Event{Kind: kind, Subject: key, Body: string(body)})
}
