package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Today a ticket's machine is always the conductor: worker
// machines come with later parts.
func TestConductorOnlyChoosesTheConductor(t *testing.T) {
	t.Parallel()
	got, err := ConductorOnly{}.Place(context.Background(), tracker.Ticket{Key: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine != Conductor || got.Why == "" {
		t.Errorf("place = %+v; want the conductor, with a reason", got)
	}
}

// recordingPlacement asks next and records each ticket it is asked to
// place.
type recordingPlacement struct {
	next Placement
	mu   sync.Mutex
	keys []string
}

func (p *recordingPlacement) Place(ctx context.Context, t tracker.Ticket) (Place, error) {
	p.mu.Lock()
	p.keys = append(p.keys, t.Key)
	p.mu.Unlock()
	return p.next.Place(ctx, t)
}

// workerPlacement chooses a worker machine, which a run with no Remote
// cannot hand work to.
type workerPlacement struct{}

func (workerPlacement) Place(context.Context, tracker.Ticket) (Place, error) {
	return Place{Machine: "ann-mbp", Why: "it has a free slot"}, nil
}

type failingPlacement struct{}

func (failingPlacement) Place(context.Context, tracker.Ticket) (Place, error) {
	return Place{}, errors.New("no machine answers")
}

// The scheduler asks its placement where each ticket builds before it
// starts, and with today's placement every ticket builds here as before.
// A placement that fails, or chooses a worker before workers can build,
// leaves the ticket on the conductor.
func TestSchedulerPlacesEachTicketBeforeItBuilds(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]Placement{"conductor only": ConductorOnly{}, "failing": failingPlacement{}, "worker": workerPlacement{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			buildsHere(t, next)
		})
	}
}

// buildsHere runs DEV-1 and DEV-2 with next placing them and checks each
// was placed once and built on the conductor as before.
func buildsHere(t *testing.T, next Placement) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	p := &recordingPlacement{next: next}
	r.placement = p
	if err := r.scheduler(t, 2).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	keys := slices.Sorted(slices.Values(p.keys))
	if !slices.Equal(keys, []string{"DEV-1", "DEV-2"}) {
		t.Errorf("placed %v; want DEV-1 and DEV-2, once each", keys)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("builders started here = %d; want both tickets built on the conductor", len(r.builder.starts))
	}
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, k).State; got != StateDone {
			t.Errorf("%s = %q; want done", k, got)
		}
	}
}

// With no placement given, the scheduler uses today's: the conductor.
func TestSchedulerWithoutAPlacementUsesTheConductor(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	if _, ok := s.placement().(ConductorOnly); !ok {
		t.Errorf("placement = %T; want ConductorOnly", s.placement())
	}
}

// placedEvents are the run's placed events.
func placedEvents(t *testing.T, r *rig) []store.Event {
	t.Helper()
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Event
	for _, e := range evs {
		if e.Kind == EventPlaced {
			out = append(out, e)
		}
	}
	return out
}

// A ticket states the reason for its machine. Each placement made
// through a configured placement is recorded as a placed event on the
// ticket, with the machine and why.
func TestAPlacementIsRecordedOnTheTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.placement = Scored{Machines: fakeMachines{cands: []Candidate{roomy(Conductor)}}}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := placedEvents(t, r)
	if len(evs) != 1 || evs[0].Subject != "DEV-1" {
		t.Fatalf("placed events = %+v; want one on DEV-1", evs)
	}
	var p Placed
	if err := json.Unmarshal([]byte(evs[0].Body), &p); err != nil {
		t.Fatal(err)
	}
	if p.Machine != Conductor || !strings.Contains(p.Why, "conductor builds it") {
		t.Errorf("placed = %+v; want the conductor with its reason", p)
	}
}

// With no placement configured, nothing new is recorded.
func TestNoPlacementRecordsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if evs := placedEvents(t, r); len(evs) != 0 {
		t.Errorf("recorded %+v with no placement configured", evs)
	}
}
