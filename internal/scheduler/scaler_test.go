package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeClock is a clock a test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// eventLog keeps the events a scaler emits.
type eventLog struct {
	mu  sync.Mutex
	evs []store.Event
}

func (l *eventLog) append(_ context.Context, e store.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evs = append(l.evs, e)
}

func (l *eventLog) kinds(kind string) []store.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []store.Event
	for _, e := range l.evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (l *eventLog) subject(key string) []store.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []store.Event
	for _, e := range l.evs {
		if e.Subject == key {
			out = append(out, e)
		}
	}
	return out
}

func newTestScaler(t *testing.T, p Pools) (*scaler, *fakeClock, *eventLog) {
	t.Helper()
	if err := p.Validate(); err != nil {
		t.Fatalf("pools: %v", err)
	}
	c, log := newFakeClock(), &eventLog{}
	return newScaler(p, c.Now, defaultQAWait, log.append), c, log
}

func sizes(sc *scaler) [3]int {
	return [3]int{sc.capacity(RoleBuilder), sc.capacity(RoleQA), sc.capacity(RoleReviewer)}
}

// takeAsync takes a slot in the background; the channel gets its release
// once it has one.
func takeAsync(sc *scaler, key, role string) chan func() {
	got := make(chan func(), 1)
	go func() {
		release, err := sc.Take(context.Background(), key, role)
		if err == nil {
			got <- release
		}
	}()
	return got
}

func waitingFor(t *testing.T, sc *scaler, role string, n int) {
	t.Helper()
	waitFor(t, "slot waiters", func() bool {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		return len(sc.waits[role]) == n
	})
}

func TestDefaultPools(t *testing.T) {
	t.Parallel()
	p := DefaultPools()
	want := Pools{Builder: Pool{Min: 1, Max: 4}, QA: Pool{Min: 0, Max: 2}, Reviewer: Pool{Min: 0, Max: 1}, MaxAgents: 6}
	if p != want {
		t.Errorf("DefaultPools() = %+v, want %+v", p, want)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("default pools do not validate: %v", err)
	}
}

func TestPoolsValidate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(*Pools)
		want   string
		role   string // the role the PoolError names; empty for max_agents
	}{
		"no builder":           {func(p *Pools) { p.Builder = Pool{Min: 0, Max: 4} }, "builder", RoleBuilder},
		"min over max":         {func(p *Pools) { p.QA = Pool{Min: 3, Max: 2} }, "qa", RoleQA},
		"negative":             {func(p *Pools) { p.Reviewer = Pool{Min: -1, Max: 1} }, "reviewer", RoleReviewer},
		"no QA ever":           {func(p *Pools) { p.QA = Pool{} }, "qa", RoleQA},
		"no reviewer ever":     {func(p *Pools) { p.Reviewer = Pool{} }, "reviewer", RoleReviewer},
		"cap below the starts": {func(p *Pools) { p.MaxAgents = 3 }, "max_agents", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := DefaultPools()
			tc.mutate(&p)
			err := p.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.want)
			}
			var pe *PoolError
			if !errors.As(err, &pe) || pe.Role != tc.role {
				t.Errorf("Validate() = %#v, want a PoolError naming role %q", err, tc.role)
			}
		})
	}
}

// A run starts with one builder and adds one per tick while ready tickets
// wait, up to what max_agents leaves once QA and the reviewer each have room
// for their first agent: 6 less the architect, one QA and one reviewer is 3.
func TestScalerRampsUpOneBuilderPerTick(t *testing.T) {
	t.Parallel()
	sc, clock, log := newTestScaler(t, DefaultPools())
	if got := sizes(sc); got != [3]int{1, 0, 0} {
		t.Fatalf("start = %v, want one builder and nothing else", got)
	}
	sc.tick(context.Background(), false)
	if got := sc.capacity(RoleBuilder); got != 1 {
		t.Fatalf("a tick with nothing waiting added a builder: %d", got)
	}
	for want := 2; want <= 3; want++ {
		clock.advance(scaleInterval)
		sc.tick(context.Background(), true)
		if got := sc.capacity(RoleBuilder); got != want {
			t.Fatalf("after tick %d builders = %d, want %d", want-1, got, want)
		}
	}
	added := log.kinds(EventScaleAdded)
	if len(added) != 2 || added[0].Subject != RoleBuilder {
		t.Fatalf("scale_added events = %+v, want two for builder", added)
	}
	var b scaleBody
	if err := json.Unmarshal([]byte(added[1].Body), &b); err != nil || b.Size != 3 || b.Agents != 4 || b.Reason == "" {
		t.Errorf("second event body = %s (%v), want size 3, 4 agents and a reason", added[1].Body, err)
	}
}

func TestScalerCapsAgentsOfAllRoles(t *testing.T) {
	t.Parallel()
	sc, clock, log := newTestScaler(t, DefaultPools())
	for range 5 {
		sc.tick(context.Background(), true)
	}
	if got := sc.capacity(RoleBuilder); got != 3 {
		t.Fatalf("builders = %d, want 3: the cap keeps room for QA and the reviewer", got)
	}
	held := log.kinds(EventScaleHeld)
	if len(held) != 1 || !strings.Contains(held[0].Body, "max_agents") {
		t.Fatalf("scale_held events = %+v, want one naming max_agents however many ticks", held)
	}
	// QA and the reviewer still get their first agent, which fills the cap.
	qa := takeAsync(sc, "DEV-1", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	sc.tick(context.Background(), true)
	<-qa
	rv := takeAsync(sc, "DEV-2", RoleReviewer)
	waitingFor(t, sc, RoleReviewer, 1)
	sc.tick(context.Background(), true)
	<-rv
	if got := sizes(sc); got != [3]int{3, 1, 1} {
		t.Fatalf("pools = %v, want 3 builders, 1 QA, 1 reviewer", got)
	}
	if got := sc.agents(); got != 6 {
		t.Errorf("agents = %d, want 6 with the architect", got)
	}
	// A second QA waits however long: the cap is reached.
	takeAsync(sc, "DEV-3", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	clock.advance(time.Hour)
	sc.tick(context.Background(), true)
	if got := sc.capacity(RoleQA); got != 1 {
		t.Errorf("QA = %d over the cap", got)
	}
}

func TestScalerBuilderMaximum(t *testing.T) {
	t.Parallel()
	p := DefaultPools()
	p.Builder.Max, p.MaxAgents = 2, 20
	sc, _, log := newTestScaler(t, p)
	for range 4 {
		sc.tick(context.Background(), true)
	}
	if got := sc.capacity(RoleBuilder); got != 2 {
		t.Fatalf("builders = %d, want the maximum 2", got)
	}
	held := log.kinds(EventScaleHeld)
	if len(held) != 1 || !strings.Contains(held[0].Body, "maximum") {
		t.Errorf("scale_held events = %+v, want one naming the maximum", held)
	}
}

// QA starts when the first build reaches it; a second QA is added only once
// a build has waited for QA over five minutes.
func TestScalerAddsQAWhenBuildsWait(t *testing.T) {
	t.Parallel()
	sc, clock, log := newTestScaler(t, DefaultPools())
	first := takeAsync(sc, "DEV-1", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	// Take records the wait just after it queues, so the event may lag.
	waitFor(t, "DEV-1's wait to be recorded", func() bool { return len(log.kinds(EventSlotWaiting)) > 0 })
	if evs := log.subject("DEV-1"); len(evs) != 1 || evs[0].Kind != EventSlotWaiting {
		t.Fatalf("DEV-1 events = %+v, want it waiting for a slot", evs)
	}
	if got := SlotState(log.subject("DEV-1")); got != RoleQA {
		t.Errorf("SlotState = %q, want qa", got)
	}
	sc.tick(context.Background(), false)
	<-first
	if got := SlotState(log.subject("DEV-1")); got != "" {
		t.Errorf("SlotState once taken = %q, want none", got)
	}

	second := takeAsync(sc, "DEV-2", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	clock.advance(4 * time.Minute)
	sc.tick(context.Background(), false)
	if got := sc.capacity(RoleQA); got != 1 {
		t.Fatalf("QA = %d after a four-minute wait, want 1", got)
	}
	clock.advance(time.Minute + time.Second)
	sc.tick(context.Background(), false)
	select {
	case <-second:
	case <-time.After(waitLimit):
		t.Fatal("DEV-2 got no QA slot after waiting over five minutes")
	}
	if got := sc.capacity(RoleQA); got != 2 {
		t.Errorf("QA = %d, want 2", got)
	}
}

func TestScalerReleaseHandsTheSlotOn(t *testing.T) {
	t.Parallel()
	p := DefaultPools()
	p.QA.Min = 1
	sc, _, _ := newTestScaler(t, p)
	release, err := sc.Take(context.Background(), "DEV-1", RoleQA)
	if err != nil {
		t.Fatal(err)
	}
	next := takeAsync(sc, "DEV-2", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	release()
	select {
	case <-next:
	case <-time.After(waitLimit):
		t.Fatal("a released slot did not go to the build waiting for it")
	}
}

func TestScalerTakeStopsOnCancel(t *testing.T) {
	t.Parallel()
	sc, _, _ := newTestScaler(t, DefaultPools())
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := sc.Take(ctx, "DEV-1", RoleReviewer)
		errc <- err
	}()
	waitingFor(t, sc, RoleReviewer, 1)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Take = %v, want cancelled", err)
	}
	waitingFor(t, sc, RoleReviewer, 0)
}

// Downstream work comes first: a waiting review is added before a builder,
// so a finished build frees its builder sooner.
func TestScalerAddsOneAgentPerTickReviewerFirst(t *testing.T) {
	t.Parallel()
	sc, _, _ := newTestScaler(t, DefaultPools())
	takeAsync(sc, "DEV-1", RoleReviewer)
	waitingFor(t, sc, RoleReviewer, 1)
	sc.tick(context.Background(), true)
	if got := sizes(sc); got != [3]int{1, 0, 1} {
		t.Fatalf("pools = %v, want only the reviewer added", got)
	}
}
