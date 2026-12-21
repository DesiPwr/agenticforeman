package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrWeeklyCap means the plan's weekly usage passed its cap, so the run
// stopped starting work and ended once its running builds finished.
var ErrWeeklyCap = errors.New("weekly plan usage over its cap")

// Capacity says whether the machine has room for one more agent and its
// sandbox. live is the sandboxes running now, starting how many of them
// started since the last poll tick, so a reading may not see them yet.
// *capacity.Gate is one.
type Capacity interface {
	Check(ctx context.Context, live, starting int) capacity.Verdict
}

// Events the capacity checks write to the run's stream, each about the
// ticket that was next to start. The body is a capacityBody.
const (
	EventCapacityWaiting = "capacity_waiting" // a check failed; the ticket waits for the next tick
	EventCapacityCleared = "capacity_cleared" // a ticket that waited has started
	EventCapacityStopped = "capacity_stopped" // the weekly cap stopped the run
)

// CapacityEventKinds are the events CapacityState reads.
var CapacityEventKinds = []string{EventCapacityWaiting, EventCapacityCleared, EventCapacityStopped}

// Where a ticket stands with the capacity checks, as CapacityState reports.
const (
	CapacityWaiting = "waiting"
	CapacityCleared = "cleared"
	CapacityStopped = "stopped"
)

var capacityStates = map[string]string{
	EventCapacityWaiting: CapacityWaiting, EventCapacityCleared: CapacityCleared, EventCapacityStopped: CapacityStopped,
}

// capacityBody is a capacity event's body: the check that failed and why.
type capacityBody struct {
	Check  string `json:"check,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// CapacityState reads a ticket's capacity events, oldest first, and returns
// where it stands and, while it waits or after a stop, why.
func CapacityState(evs []store.Event) (string, string) {
	state, why := "", ""
	for _, e := range evs {
		st, ok := capacityStates[e.Kind]
		if !ok {
			continue
		}
		state, why = st, ""
		var b capacityBody
		if json.Unmarshal([]byte(e.Body), &b) == nil {
			why = b.Reason
		}
	}
	return state, why
}

// roomFor reports whether the machine has room to start the ticket's
// builder and sandbox. A failed check leaves the ticket for the next tick,
// recorded as held and said once per new reason; over the weekly cap the
// run starts nothing more.
func (s *Scheduler) roomFor(ctx context.Context, l *loop, key string) bool {
	why, ok := s.checkRoom(ctx, l, key)
	if !ok && why != "" {
		s.holdWaiting(ctx, l, key, slog.LevelInfo, why)
	}
	return ok
}

// checkRoom checks capacity for the ticket's builder and records its
// capacity events. When the check fails and the ticket is to wait, why is
// the reason its caller holds it for, so the caller keeps its own state (an
// open pull request stays in review); after a weekly stop why is empty.
func (s *Scheduler) checkRoom(ctx context.Context, l *loop, key string) (string, bool) {
	if s.d.Capacity == nil {
		return "", true
	}
	// The conductor's checks count only the tickets it builds itself.
	v := s.d.Capacity.Check(ctx, l.conductorBuilding(), l.starting)
	if v.OK() {
		if l.roomWait[key] {
			delete(l.roomWait, key)
			s.capacityEvent(ctx, key, EventCapacityCleared, capacityBody{})
		}
		l.starting++
		return "", true
	}
	if v.Stop {
		l.stopErr = fmt.Errorf("run stopped before %s: %s: %w", key, v.Reason, ErrWeeklyCap)
		s.capacityEvent(ctx, key, EventCapacityStopped, capacityBody{Check: v.Check, Reason: v.Reason})
		s.log.Warn("run stopped by capacity", "ticket", key, "check", v.Check, "reason", v.Reason)
		return "", false
	}
	why := "waits for capacity: " + v.Reason
	if v.Check == capacity.CheckUsage {
		// Said as a plan usage wait, with the figure and the machine it
		// is the conductor's, wherever it shows.
		why = WaitPlanUsage + ": the conductor's " + v.Reason
	}
	if l.awaiting[key] != why {
		s.capacityEvent(ctx, key, EventCapacityWaiting, capacityBody{Check: v.Check, Reason: v.Reason})
	}
	l.roomWait[key] = true
	return why, false
}

// forgetRoomWaits drops tickets no longer ready, waiting to retry or open
// for review from those waiting for capacity, so a run does not wait on
// them for ever.
func (l *loop) forgetRoomWaits(ready map[string]bool) {
	for key := range l.roomWait {
		_, open := l.waiting[key]
		if !ready[key] && l.retries[key] == nil && !open {
			delete(l.roomWait, key)
		}
	}
}

func (s *Scheduler) capacityEvent(ctx context.Context, key, kind string, b capacityBody) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record capacity event", "ticket", key, "kind", kind, "err", err)
	}
}
