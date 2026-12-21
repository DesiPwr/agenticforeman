package scheduler

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// overMachines are the conductor and naresh-1 as placement reads them: the
// conductor warm and the better choice until over says its plan usage is
// at 86%, naresh-1 at 24% throughout, under the 80% limit.
type overMachines struct{ over *atomic.Bool }

func (m overMachines) Candidates(context.Context, tracker.Ticket) (Need, []Candidate, error) {
	conductor := Candidate{Machine: Conductor, FreeSlots: 1, Warm: true, ImagesBuilt: true, FreeMemoryMB: 16384, CPUIdle: -1, Usage: 0.1}
	if m.over.Load() {
		conductor.Usage = 0.86
	}
	worker := Candidate{Machine: "naresh-1", FreeSlots: 99, FreeMemoryMB: 8192, CPUIdle: 60, Usage: 0.24}
	return Need{Repo: "acme/web", UsageLimit: 0.8}, []Candidate{conductor, worker}, nil
}

// conductorMeter is the conductor's own capacity check, failing for plan
// usage alone once over is set.
type conductorMeter struct{ over *atomic.Bool }

func (c conductorMeter) Check(context.Context, int, int) capacity.Verdict {
	if c.over.Load() {
		return capacity.Verdict{Check: capacity.CheckUsage, Reason: "plan usage 86% is at or over 80%"}
	}
	return capacity.Verdict{}
}

// The conductor over the plan usage limit holds no ticket pinned
// to a worker under it; the run's usage gate reads the machine the ticket
// is placed on.
func TestAConductorOverItsUsageLimitStartsATicketPinnedToAWorkerUnderIt(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"naresh-1": 1})
	over := &atomic.Bool{}
	over.Store(true)
	r.placement = Scored{Machines: overMachines{over: over}}
	pin(t, r, "DEV-1", "naresh-1")
	done := runAsync(context.Background(), r.withCapacity(t, 1, conductorMeter{over: over}))
	workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := w.on("DEV-1"); got != "naresh-1" || len(r.builder.starts) != 0 {
		t.Errorf("DEV-1 built on %q with %d conductor builds; want naresh-1 alone", got, len(r.builder.starts))
	}
}

// A ticket whose turn the conductor refused for plan usage goes on
// on the machine it is now placed on, when that one is under the limit:
// the worker it was pinned to while it waited, or the worker placement
// chooses. The conductor's usage does not hold it, nor is it held for a
// person as a stall retry pinned to a worker is.
func TestATicketWaitingOnTheConductorsUsageGoesOnOnAWorkerUnderIt(t *testing.T) {
	t.Parallel()
	for name, pinned := range map[string]bool{"pinned to the worker": true, "placement's choice": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, fw := workerRig(t, 1, map[string]int{"naresh-1": 1})
			w := &orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}
			r.workers = w
			over := &atomic.Bool{}
			r.placement = Scored{Machines: overMachines{over: over}}
			r.builder.scripts["DEV-1"] = []turn{{err: fmt.Errorf("plan usage 86%% is at or over 80%%: %w", runtime.ErrUsageCap)}}
			done := runAsync(context.Background(), r.withCapacity(t, 1, conductorMeter{over: over}))
			receive(t, r.builder.startedCh, "the conductor's builder never started")
			over.Store(true)
			if pinned {
				pin(t, r, "DEV-1", "naresh-1")
			}
			close(r.builder.release)
			workerStarted(t, fw)
			close(fw.release)
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := fw.on("DEV-1"); got != "naresh-1" {
				t.Errorf("DEV-1 went on on %q; want naresh-1", got)
			}
			if got := r.ticket(t, "DEV-1").State; got != StateDone {
				t.Errorf("DEV-1 = %q; want done", got)
			}
		})
	}
}
