package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The roles the scaler keeps pools of. The architect is outside them: there
// is always one, so it counts towards max_agents but is never added.
const (
	RoleBuilder  = hub.RoleBuilder
	RoleQA       = hub.RoleQA
	RoleReviewer = hub.RoleReviewer
)

const (
	scaleInterval = 30 * time.Second
	defaultQAWait = 5 * time.Minute
)

// Scaler events. scale_added and scale_held are about a role, named as the
// subject; slot_waiting and slot_taken about a ticket waiting for an agent.
const (
	EventScaleAdded  = "scale_added"
	EventScaleHeld   = "scale_held"
	EventSlotWaiting = "slot_waiting"
	EventSlotTaken   = "slot_taken"
)

// SlotEventKinds are the events SlotState reads.
var SlotEventKinds = []string{EventSlotWaiting, EventSlotTaken}

// SlotState is the role a ticket waits for an agent of, read from its slot
// events oldest first; empty when it waits for none.
func SlotState(evs []store.Event) string {
	role := ""
	for _, e := range evs {
		var b scaleBody
		switch e.Kind {
		case EventSlotWaiting:
			if json.Unmarshal([]byte(e.Body), &b) == nil {
				role = b.Role
			}
		case EventSlotTaken:
			role = ""
		}
	}
	return role
}

// scaleBody is a scaler event's body. Size is the role's pool and Agents
// those of all roles, the architect included, after the step.
type scaleBody struct {
	Role   string `json:"role"`
	Size   int    `json:"size,omitempty"`
	Agents int    `json:"agents,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Pool is how many agents of one role a run may have: it starts with Min,
// and the scaler adds agents up to Max.
type Pool struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Pools are a run's role pools and MaxAgents, the cap on agents of all
// roles, the architect included.
type Pools struct {
	Builder   Pool `json:"builder"`
	QA        Pool `json:"qa"`
	Reviewer  Pool `json:"reviewer"`
	MaxAgents int  `json:"max_agents"`
}

// DefaultPools are the design's pools for one machine.
func DefaultPools() Pools {
	return Pools{Builder: Pool{Min: 1, Max: 4}, QA: Pool{Min: 0, Max: 2}, Reviewer: Pool{Min: 0, Max: 1}, MaxAgents: 6}
}

// PoolError is pools Validate refuses: the role whose pool is wrong, or no
// role when max_agents is, so a caller names the setting without reading
// the text.
type PoolError struct {
	Role   string
	Reason string
}

func (e *PoolError) Error() string { return "scheduler: " + e.Reason }

func poolErr(role, format string, args ...any) error {
	return &PoolError{Role: role, Reason: fmt.Sprintf(format, args...)}
}

// Validate refuses pools a run could deadlock in: every build needs a
// builder, QA and a reviewer, so each must be able to get one under the cap.
// The error is a *PoolError.
func (p Pools) Validate() error {
	for _, r := range []struct {
		role string
		pool Pool
	}{{RoleBuilder, p.Builder}, {RoleQA, p.QA}, {RoleReviewer, p.Reviewer}} {
		switch {
		case r.pool.Min < 0 || r.pool.Max < r.pool.Min:
			return poolErr(r.role, "the %s pool %d to %d is not a range", r.role, r.pool.Min, r.pool.Max)
		case r.pool.Max < 1:
			return poolErr(r.role, "the %s pool needs a maximum of at least 1: every build needs one", r.role)
		}
	}
	if p.Builder.Min < 1 {
		return poolErr(RoleBuilder, "the %s pool needs a minimum of at least 1: a run starts with one", RoleBuilder)
	}
	if least := 1 + p.Builder.Min + max(p.QA.Min, 1) + max(p.Reviewer.Min, 1); p.MaxAgents < least {
		return poolErr("", "max_agents %d is under %d, the architect, the starting builders and one QA and reviewer",
			p.MaxAgents, least)
	}
	return nil
}

func (p Pools) pool(role string) Pool {
	switch role {
	case RoleQA:
		return p.QA
	case RoleReviewer:
		return p.Reviewer
	}
	return p.Builder
}

// waiter is a ticket waiting for an agent of one role, since when.
type waiter struct {
	key   string
	since time.Time
}

// scaler keeps a run's role pools. Builders are taken by the conductor's
// loop, which counts its own; QA and reviewer slots are taken by builds in
// the review gate, so it is safe for concurrent use. The scaler itself only
// grows pools: an agent is a process only while it takes a turn, so an idle
// slot costs nothing. New pools (setPools) cut each role to its new maximum,
// and then under max_agents, letting slots in use finish first.
type scaler struct {
	pools  Pools
	now    func() time.Time
	qaWait time.Duration
	emit   func(ctx context.Context, e store.Event)

	mu    sync.Mutex
	size  map[string]int
	busy  map[string]int // QA and reviewer slots in use
	waits map[string][]*waiter
	wake  chan struct{} // closed and replaced whenever a slot may have come free
	held  string        // why nothing was added at the last tick that wanted to, so each reason is said once
}

func newScaler(p Pools, now func() time.Time, qaWait time.Duration, emit func(context.Context, store.Event)) *scaler {
	return &scaler{
		pools: p, now: now, qaWait: qaWait, emit: emit,
		size: map[string]int{RoleBuilder: p.Builder.Min, RoleQA: p.QA.Min, RoleReviewer: p.Reviewer.Min},
		busy: map[string]int{}, waits: map[string][]*waiter{}, wake: make(chan struct{}),
	}
}

// capacity is how many agents of the role the run has now.
func (sc *scaler) capacity(role string) int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.size[role]
}

// agents counts agents of all roles, the architect included.
func (sc *scaler) agents() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.agentsLocked()
}

func (sc *scaler) agentsLocked() int {
	return 1 + sc.size[RoleBuilder] + sc.size[RoleQA] + sc.size[RoleReviewer]
}

// reserve is the room another role must keep under the cap: QA and the
// reviewer each keep one until they have an agent, or a build that reached
// them would wait for ever.
func (sc *scaler) reserve(role string) int {
	n := 0
	for _, r := range []string{RoleQA, RoleReviewer} {
		if r != role && sc.size[r] == 0 {
			n++
		}
	}
	return n
}

// demand is a role work waits for, and why.
type demand struct {
	role, reason string
}

// demands lists the roles work waits for, downstream first: a build that
// finishes review frees its builder, so reviews and QA go before builders.
// QA's first agent starts when the first build reaches it; more only once a
// build has waited for QA longer than qaWait.
func (sc *scaler) demands(now time.Time, wantBuilder bool) []demand {
	var ds []demand
	if len(sc.waits[RoleReviewer]) > 0 {
		ds = append(ds, demand{RoleReviewer, "a branch waits for review"})
	}
	if q := sc.waits[RoleQA]; len(q) > 0 {
		switch waited := now.Sub(q[0].since); {
		case sc.size[RoleQA] == 0:
			ds = append(ds, demand{RoleQA, "a build waits for QA"})
		case waited > sc.qaWait:
			ds = append(ds, demand{RoleQA, fmt.Sprintf("a build has waited for QA over %s", sc.qaWait)})
		}
	}
	if wantBuilder {
		ds = append(ds, demand{RoleBuilder, "a ready ticket waits for a builder"})
	}
	return ds
}

// tick adds at most one agent, to the first role work waits for that its
// pool and max_agents leave room for. wantBuilder says a ready ticket waits
// for a builder. When work waits but nothing can be added, it says why once.
func (sc *scaler) tick(ctx context.Context, wantBuilder bool) {
	sc.mu.Lock()
	ev, ok := sc.step(wantBuilder)
	sc.mu.Unlock()
	if ok {
		sc.emit(ctx, ev)
	}
}

func (sc *scaler) step(wantBuilder bool) (store.Event, bool) {
	var held *demand // the first role work waits for that could not be added
	for _, d := range sc.demands(sc.now(), wantBuilder) {
		p := sc.pools.pool(d.role)
		if sc.size[d.role] >= p.Max {
			if held == nil {
				held = &demand{d.role, fmt.Sprintf("%s, but the %s pool is at its maximum %d", d.reason, d.role, p.Max)}
			}
			continue
		}
		// A later role may still fit: it may keep less room for the others.
		if sc.agentsLocked()+1+sc.reserve(d.role) > sc.pools.MaxAgents {
			if held == nil {
				held = &demand{d.role, fmt.Sprintf("%s, but max_agents %d is reached", d.reason, sc.pools.MaxAgents)}
			}
			continue
		}
		sc.size[d.role]++
		sc.held = ""
		sc.broadcast()
		return sc.event(EventScaleAdded, d.role, d.reason), true
	}
	if held == nil || held.reason == sc.held {
		return store.Event{}, false
	}
	sc.held = held.reason
	return sc.event(EventScaleHeld, held.role, held.reason), true
}

func (sc *scaler) event(kind, role, reason string) store.Event {
	body, _ := json.Marshal(scaleBody{Role: role, Size: sc.size[role], Agents: sc.agentsLocked(), Reason: reason})
	return store.Event{Kind: kind, Subject: role, Body: string(body)}
}

// broadcast wakes every build waiting for a slot to look again.
func (sc *scaler) broadcast() {
	close(sc.wake)
	sc.wake = make(chan struct{})
}

// Take waits for a QA or reviewer slot for the ticket, in the order builds
// asked, and returns what gives it back. A wait is recorded as the ticket's
// slot events, so its state shows what it waits for. A cancel stops the wait.
func (sc *scaler) Take(ctx context.Context, key, role string) (func(), error) {
	sc.mu.Lock()
	if len(sc.waits[role]) == 0 && sc.busy[role] < sc.size[role] {
		sc.busy[role]++
		sc.mu.Unlock()
		return sc.releaser(role), nil
	}
	w := &waiter{key: key, since: sc.now()}
	sc.waits[role] = append(sc.waits[role], w)
	sc.mu.Unlock()
	sc.ticketEvent(ctx, EventSlotWaiting, key, role)
	for {
		sc.mu.Lock()
		if sc.waits[role][0] == w && sc.busy[role] < sc.size[role] {
			sc.waits[role] = sc.waits[role][1:]
			sc.busy[role]++
			sc.broadcast()
			sc.mu.Unlock()
			sc.ticketEvent(ctx, EventSlotTaken, key, role)
			return sc.releaser(role), nil
		}
		wake := sc.wake
		sc.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			sc.leave(role, w)
			sc.ticketEvent(context.WithoutCancel(ctx), EventSlotTaken, key, "")
			return nil, fmt.Errorf("wait for a %s slot: %w", role, ctx.Err())
		}
	}
}

// leave drops a waiter that stopped waiting, so the next one is first.
func (sc *scaler) leave(role string, w *waiter) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.waits[role] = slices.DeleteFunc(sc.waits[role], func(o *waiter) bool { return o == w })
	sc.broadcast()
}

func (sc *scaler) releaser(role string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			sc.mu.Lock()
			defer sc.mu.Unlock()
			sc.busy[role]--
			sc.broadcast()
		})
	}
}

// ticketEvent records a ticket starting or ending a wait for a role's agent.
func (sc *scaler) ticketEvent(ctx context.Context, kind, key, role string) {
	body, _ := json.Marshal(scaleBody{Role: role})
	sc.emit(ctx, store.Event{Kind: kind, Subject: key, Body: string(body)})
}
