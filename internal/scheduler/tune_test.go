package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// tuner hands the scheduler whatever tuning the test last set.
type tuner struct {
	mu    sync.Mutex
	t     Tuning
	err   error
	calls int
}

func (tu *tuner) set(t Tuning, err error) {
	tu.mu.Lock()
	defer tu.mu.Unlock()
	tu.t, tu.err = t, err
}

func (tu *tuner) read() int {
	tu.mu.Lock()
	defer tu.mu.Unlock()
	return tu.calls
}

func (tu *tuner) tune(context.Context) (Tuning, error) {
	tu.mu.Lock()
	defer tu.mu.Unlock()
	tu.calls++
	return tu.t, tu.err
}

// Lower pools take agents away: each role is cut to its new maximum, then
// builders, QA and reviewers in turn down to their minimum (QA and the
// reviewer keep one) until max_agents holds. A slot in use is kept until it
// is given back, and nobody else gets it.
func TestLowerPoolsShrinkTheRunsAgents(t *testing.T) {
	t.Parallel()
	p := DefaultPools()
	p.Builder.Min, p.QA.Min, p.Reviewer.Min, p.MaxAgents = 4, 2, 1, 8
	sc, _, _ := newTestScaler(t, p)
	if got := sizes(sc); got != [3]int{4, 2, 1} {
		t.Fatalf("sizes = %v", got)
	}
	release, err := sc.Take(context.Background(), "DEV-1", RoleQA)
	if err != nil {
		t.Fatal(err)
	}
	lower := DefaultPools() // builders 1 to 4, QA 0 to 2, reviewer 0 to 1, 6 agents
	lower.QA.Max = 1
	sc.setPools(lower)
	if got := sizes(sc); got != [3]int{3, 1, 1} || sc.agents() != 6 {
		t.Fatalf("sizes = %v with %d agents; want 3 builders, 1 QA, 1 reviewer within 6", got, sc.agents())
	}
	// The one QA slot is in use, so another build waits for it.
	next := takeAsync(sc, "DEV-2", RoleQA)
	waitingFor(t, sc, RoleQA, 1)
	release()
	select {
	case r := <-next:
		r()
	case <-time.After(waitLimit):
		t.Fatal("the QA slot given back did not go to the waiting build")
	}
	tight := DefaultPools()
	tight.Builder.Max, tight.MaxAgents = 4, 4
	sc.setPools(tight)
	if got := sizes(sc); got != [3]int{1, 1, 1} || sc.agents() != 4 {
		t.Fatalf("sizes = %v with %d agents; want one of each within 4", got, sc.agents())
	}
}

// A smaller builder pool, set while builds run, holds new starts until the
// run is under it, and the run records what it took.
func TestALowerBuilderPoolHoldsNewStarts(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	r.builder.hold = true
	p := DefaultPools()
	p.Builder.Min, p.MaxAgents = 2, 10
	s := r.schedulerWith(t, p)
	tu := &tuner{t: Tuning{Pools: p, Poll: r.poll}}
	s.cfg.Tune = tu.tune
	ticks := make(chan time.Time)
	s.scaleTicks = ticks
	done := runAsync(context.Background(), s)
	// The two start at once, so either may be first.
	first, second := started(t, r), started(t, r)
	if first > second {
		first, second = second, first
	}
	if first != "DEV-1" || second != "DEV-2" {
		t.Fatalf("builds = %s, %s; want DEV-1 and DEV-2", first, second)
	}
	lower := p
	lower.Builder.Min, lower.Builder.Max = 1, 1
	tu.set(Tuning{Pools: lower, Poll: r.poll}, nil)
	ticks <- time.Now()
	waitFor(t, "the builder pool cut to one", func() bool { return s.scale.capacity(RoleBuilder) == 1 })
	close(r.builder.release)
	waitFor(t, "DEV-3 to build once the run is under the pool", func() bool { return r.ticketState("DEV-3") != StateQueued })
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "run", EventSettingsApplied)
	if err != nil || len(evs) != 1 {
		t.Fatalf("settings_applied events = %+v, %v; want one", evs, err)
	}
}

// A bigger builder pool, set while the run builds, adds a builder at the
// next scaler tick with no restart; the run records what it took.
func TestASettingsChangeAppliesFromTheNextScalerTick(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	p := DefaultPools()
	p.Builder.Max, p.MaxAgents = 1, 10
	s := r.schedulerWith(t, p)
	tu := &tuner{t: Tuning{Pools: p, Poll: r.poll}}
	s.cfg.Tune = tu.tune
	ticks := make(chan time.Time)
	s.scaleTicks = ticks
	done := runAsync(context.Background(), s)

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	waitFor(t, "DEV-2 queued", func() bool { return r.ticketState("DEV-2") == StateQueued })
	ticks <- time.Now()
	waitFor(t, "the pool held at one builder", func() bool {
		evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, RoleBuilder, EventScaleHeld)
		return err == nil && len(evs) == 1
	})
	noMoreStarts(t, r)

	// A refused tuning, and one that cannot be read, change nothing. Each
	// tick is let read its tuning before the next is set.
	tickAndRead := func() {
		n := tu.read()
		ticks <- time.Now()
		waitFor(t, "the tick to read the settings", func() bool { return tu.read() > n })
	}
	bad := p
	bad.MaxAgents = 2
	tu.set(Tuning{Pools: bad, Poll: r.poll}, nil)
	tickAndRead()
	tu.set(Tuning{}, errors.New("store gone"))
	tickAndRead()
	noMoreStarts(t, r)

	more := p
	more.Builder.Max = 3
	tu.set(Tuning{Pools: more, Poll: time.Second}, nil)
	ticks <- time.Now()
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once the pool grew", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "run", EventSettingsApplied, EventSettingsRefused)
	if err != nil || len(evs) != 2 || evs[0].Kind != EventSettingsRefused || evs[1].Kind != EventSettingsApplied {
		t.Fatalf("settings events = %+v, %v; want one refused, then one applied", evs, err)
	}
}
