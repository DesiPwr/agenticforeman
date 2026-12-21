package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// usageMeter is a machine whose plan usage a test raises over the limit
// and lowers again; its capacity check fails only for usage.
type usageMeter struct{ over atomic.Bool }

func (u *usageMeter) Check(context.Context, int, int) capacity.Verdict {
	if u.over.Load() {
		return capacity.Verdict{Check: capacity.CheckUsage, Reason: "plan usage 80% is at or over 80%"}
	}
	return capacity.Verdict{}
}

// usageRefusal is the error a runtime gives a turn it refused for plan
// usage, as the review gate wraps it.
func usageRefusal(key string) error {
	return fmt.Errorf("review %s: QA: plan usage 80%% is at or over 80%%: %w", key, runtime.ErrUsageCap)
}

// The review gate after a base merge was refused for
// plan usage. The ticket waits on usage, the run goes on, and once usage
// falls the gate runs again and the merge is pushed, with no person.
func TestAReviewGateRefusedForPlanUsageGoesOnOnceUsageFalls(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	meter := &usageMeter{}
	s.d.Capacity = meter
	b.conflicts["DEV-1"] = []string{"a.go"}
	r.gate.mu.Lock()
	r.gate.refuse = func(key string, run int) error {
		if run != 2 {
			return nil
		}
		meter.over.Store(true)
		return usageRefusal(key)
	}
	r.gate.mu.Unlock()
	done := runAsync(context.Background(), s)

	waitFor(t, "DEV-1 waiting on plan usage", func() bool {
		if len(done) > 0 {
			t.Fatalf("the run ended on the refusal: %v", <-done)
		}
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-1")
		return err == nil && tk.State == StateQueued && strings.HasPrefix(tk.Waits, WaitPlanUsage)
	})
	if tk := r.ticket(t, "DEV-1"); !strings.Contains(tk.Waits, "80%") {
		t.Errorf("waits = %q, want the usage figure", tk.Waits)
	}
	if kinds := stallKinds(t, r); slices.Contains(kinds, EventStallHeld) || slices.Contains(kinds, EventStalled) {
		t.Errorf("stall events %v, want none: a usage refusal is not a stall", kinds)
	}
	passes(t, r, 3)
	select {
	case err := <-done:
		t.Fatalf("the run ended while DEV-1 waited on usage: %v", err)
	default:
	}
	if n := gateRuns(r, "DEV-1"); n != 2 {
		t.Errorf("gate ran %d times while usage was over, want no new run", n)
	}

	meter.over.Store(false)
	waitFor(t, "the gate to run again once usage fell", func() bool { return gateRuns(r, "DEV-1") == 3 })
	waitFor(t, "the merge pushed", func() bool {
		r.shipper.mu.Lock()
		defer r.shipper.mu.Unlock()
		return r.shipper.publishes["DEV-1"] == 2
	})
	waitFor(t, "DEV-1 back in review", func() bool { return r.ticket(t, "DEV-1").State == StateReview })
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done", got)
	}
}

// A builder refused for plan usage on one ticket does not end the run:
// the others build, and the refused one goes on once usage falls.
func TestAPlanUsageRefusalWaitsAndTheRunGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	meter := &usageMeter{}
	s := r.withCapacity(t, 1, meter)
	r.builder.scripts["DEV-1"] = []turn{{err: fmt.Errorf("plan usage 80%% is at or over 80%%: %w", runtime.ErrUsageCap)}, {text: doneReport}}
	err := finish(t, runAsync(context.Background(), s))
	if errors.Is(err, runtime.ErrUsageCap) {
		t.Fatalf("Run err = %v: a usage refusal ended the run", err)
	}
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, key).State; got != StateDone {
			t.Errorf("%s = %q, want done", key, got)
		}
	}
	if kinds := stallKinds(t, r); slices.Contains(kinds, EventStallHeld) {
		t.Errorf("stall events %v, want DEV-1 never held", kinds)
	}
}

// The wait a refused ticket is saved with names the figure, which Home and
// the inbox read back from it.
func TestUsageWaitTextNamesTheFigure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		waits  string
		figure string
		ok     bool
	}{
		{UsageWaitText(usageRefusal("DEV-1")), "plan usage 80% is at or over 80%", true},
		{UsageWaitText(fmt.Errorf("agent: limit reached: %w", runtime.ErrUsageCap)), "agent: limit reached", true},
		{WaitPlanUsage + ": the conductor's plan usage 86% is at or over 80%", "the conductor's plan usage 86% is at or over 80%", true},
		{pinWait("naresh-1", "its plan usage 86% is at or over 80%"), "naresh-1's plan usage 86% is at or over 80%", true},
		{pinWait("naresh-1", "it has no free slot"), "", false},
		{WaitBuilder, "", false},
		{"waits for capacity: plan usage 80% is at or over 80%", "", false},
	}
	for _, tt := range tests {
		figure, ok := UsageWaitFigure(tt.waits)
		if figure != tt.figure || ok != tt.ok {
			t.Errorf("UsageWaitFigure(%q) = %q, %v; want %q, %v", tt.waits, figure, ok, tt.figure, tt.ok)
		}
	}
}

func gateRuns(r *rig, key string) int {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	return r.gate.runs[key]
}
