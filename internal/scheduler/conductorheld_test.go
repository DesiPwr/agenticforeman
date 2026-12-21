package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
)

// holdsAlways is a conductor whose own capacity check always fails.
type holdsAlways struct{ v capacity.Verdict }

func (h holdsAlways) Check(context.Context, int, int) capacity.Verdict { return h.v }

// A conductor over its own load cap is ruled out of placement,
// so a ticket goes to an idle worker rather than waiting on the conductor,
// and the reason says why the conductor was passed over.
func TestAConductorOverItsCapLeavesTheTicketToAnIdleWorker(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	// The conductor outscores the worker on its figures, as a warm one does.
	r.placement = Scored{Machines: fakeMachines{need: Need{Repo: "acme/web"}, cands: []Candidate{
		{Machine: Conductor, FreeSlots: 1, Warm: true, ImagesBuilt: true, FreeMemoryMB: 16384, CPUIdle: -1},
		{Machine: "ann-mbp", FreeSlots: 99, FreeMemoryMB: 8192, CPUIdle: 60},
	}}}
	load := capacity.Verdict{Check: capacity.CheckLoad, Reason: "load average 20.75 is at or over the cap of 16.00"}
	done := runAsync(context.Background(), r.withCapacity(t, 1, holdsAlways{v: load}))
	key := workerStarted(t, w)
	close(r.builder.release)
	close(w.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if w.on(key) != "ann-mbp" || len(r.builder.starts) != 0 {
		t.Fatalf("built %s on %q with %d conductor builds; want it on ann-mbp and none on the conductor",
			key, w.on(key), len(r.builder.starts))
	}
	evs := placedEvents(t, r)
	if len(evs) != 1 {
		t.Fatalf("placed events = %d; want 1", len(evs))
	}
	if why := decodePlaced(t, evs[0].Body).Why; !strings.Contains(why, "conductor") || !strings.Contains(why, load.Reason) {
		t.Errorf("why = %q; want it to say the conductor was held: %s", why, load.Reason)
	}
}

// With no worker free, a conductor over its cap is not ruled out: the
// ticket waits for capacity on the conductor as before.
func TestAConductorOverItsCapWithNoWorkerFreeStillWaits(t *testing.T) {
	t.Parallel()
	cands := withRoom([]Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true}},
		Room{ConductorFree: 1, ConductorHeld: ""})
	if cands[0].Held != "" {
		t.Errorf("conductor held %q with no hold given; want none", cands[0].Held)
	}
	held := withRoom([]Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true}, roomy("w1")},
		Room{ConductorFree: 1, ConductorHeld: "its own checks hold it", WorkerFree: map[string]int{"w1": 2}})
	if held[0].Held != "its own checks hold it" || held[1].Held != "" {
		t.Errorf("candidates = %+v; want only the conductor held", held)
	}
}
