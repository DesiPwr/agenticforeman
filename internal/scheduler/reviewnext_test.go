package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// reviewingWorkers are ordered workers that also take a ticket's review
// alone, recording each by the machine it was granted to.
type reviewingWorkers struct {
	*orderedWorkers
	reviews map[string]string
}

func (w *reviewingWorkers) Review(ctx context.Context, machine string, t tracker.Ticket, o WorkOrder) (github.PR, error) {
	w.mu.Lock()
	w.reviews[t.Key] = machine
	w.orders[t.Key] = o
	w.mu.Unlock()
	w.started <- t.Key
	select {
	case <-w.release:
	case <-ctx.Done():
		return github.PR{}, fmt.Errorf("fake review: %w", ctx.Err())
	}
	pr, err := w.shipper.Publish(ctx, ship.Ticket{Key: t.Key, Title: t.Title}, ship.Work{})
	if err != nil {
		return github.PR{}, fmt.Errorf("fake review: %w", err)
	}
	return pr, nil
}

func (w *reviewingWorkers) reviewedOn(key string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reviews[key]
}

// A ticket whose review gate the conductor refused for plan usage
// needs its review next, not a build: once it is pinned to a worker under
// the limit, the run grants that worker its review, and no builder runs
// again, there or on the conductor.
func TestAGateRefusedForUsageHasItsReviewPlacedOnThePinnedWorker(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"naresh-1": 1})
	w := &reviewingWorkers{orderedWorkers: &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}, reviews: map[string]string{}}
	r.workers = w
	over := &atomic.Bool{}
	r.placement = Scored{Machines: overMachines{over: over}}
	r.gate.mu.Lock()
	r.gate.refuse = func(key string, run int) error {
		if run != 1 {
			return nil
		}
		over.Store(true)
		return usageRefusal(key)
	}
	r.gate.mu.Unlock()
	done := runAsync(context.Background(), r.withCapacity(t, 1, conductorMeter{over: over}))
	receive(t, r.builder.startedCh, "the conductor's builder never started")
	pin(t, r, "DEV-1", "naresh-1")
	close(r.builder.release)
	workerStarted(t, fw)
	close(fw.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := w.reviewedOn("DEV-1"); got != "naresh-1" {
		t.Errorf("DEV-1's review was granted to %q; want naresh-1", got)
	}
	if n := fw.buildsOf("DEV-1"); n != 0 {
		t.Errorf("DEV-1 had %d build grants on a worker; want none, as its next step is its review", n)
	}
	if n := len(r.builder.starts); n != 1 {
		t.Errorf("the conductor started %d builders; want the first alone", n)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q; want done", got)
	}
}

// A ticket with no pinned machine whose review gate the conductor
// refused for plan usage goes on with its review alone on the conductor
// once usage falls: the gate runs again and no second builder starts.
func TestAGateRefusedForUsageGoesOnWithTheReviewAloneOnTheConductor(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	meter := &usageMeter{}
	s := r.withCapacity(t, 1, meter)
	r.gate.mu.Lock()
	r.gate.refuse = func(key string, run int) error {
		if run != 1 {
			return nil
		}
		meter.over.Store(true)
		return usageRefusal(key)
	}
	r.gate.mu.Unlock()
	done := runAsync(context.Background(), s)
	waitFor(t, "DEV-1 waiting on plan usage", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-1")
		return err == nil && tk.State == StateQueued && strings.HasPrefix(tk.Waits, WaitPlanUsage)
	})
	meter.over.Store(false)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantReviewAlone(t, r)
}

// A ticket whose review gate never ran after its build, as it
// could not start, has its review, not a new builder, as its retry.
func TestAGateThatNeverRanIsRetriedAsTheReviewAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.mu.Lock()
	r.gate.refuse = func(_ string, run int) error {
		if run != 1 {
			return nil
		}
		return errors.New("the gate could not start its QA agent")
	}
	r.gate.mu.Unlock()
	a := &fakeArchitect{stallDecisions: []string{plan.StallRetry}}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantReviewAlone(t, r)
}

// A ticket pinned to a worker whose review gate never ran after
// its build is not held for a person to build it again: its retry grants
// the pinned worker its review, and no builder runs again anywhere.
func TestAGateThatNeverRanHasItsReviewPlacedOnThePinnedWorker(t *testing.T) {
	t.Parallel()
	r, fw := workerRig(t, 1, map[string]int{"naresh-1": 1})
	w := &reviewingWorkers{orderedWorkers: &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}, reviews: map[string]string{}}
	r.workers = w
	r.placement = Scored{Machines: overMachines{over: &atomic.Bool{}}}
	r.gate.mu.Lock()
	r.gate.refuse = func(_ string, run int) error {
		if run != 1 {
			return nil
		}
		return errors.New("the gate could not start its QA agent")
	}
	r.gate.mu.Unlock()
	a := &fakeArchitect{stallDecisions: []string{plan.StallRetry}}
	done := runAsync(context.Background(), r.brokered(t, 1, a))
	receive(t, r.builder.startedCh, "the conductor's builder never started")
	pin(t, r, "DEV-1", "naresh-1")
	close(r.builder.release)
	workerStarted(t, fw)
	close(fw.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := w.reviewedOn("DEV-1"); got != "naresh-1" {
		t.Errorf("DEV-1's review was granted to %q; want naresh-1", got)
	}
	if n := fw.buildsOf("DEV-1"); n != 0 {
		t.Errorf("DEV-1 had %d build grants on a worker; want none, as its next step is its review", n)
	}
	if n := len(r.builder.starts); n != 1 {
		t.Errorf("the conductor started %d builders; want the first alone", n)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q; want done", got)
	}
}

// wantReviewAlone checks DEV-1 had one builder, its gate ran a second time
// and it ended done.
func wantReviewAlone(t *testing.T, r *rig) {
	t.Helper()
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 1 {
		t.Errorf("DEV-1 had %d builder turns; want the first alone, as its next step was its review", n)
	}
	if n := gateRuns(r, "DEV-1"); n != 2 {
		t.Errorf("the gate ran %d times; want 2, the refused one and the review", n)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q; want done", got)
	}
}
