package scheduler

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// markFirst records key marked first in r's run, or its mark cleared, as
// afm first does.
func markFirst(t *testing.T, r *rig, key string, cleared bool) {
	t.Helper()
	kind := EventTicketFirst
	if cleared {
		kind = EventTicketFirstCleared
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: kind, Subject: key, Body: "naresh"}); err != nil {
		t.Fatal(err)
	}
}

// With one free builder, two ready unmarked tickets ahead in the plan and
// one ready marked ticket last, the marked one starts.
func TestAMarkedTicketTakesTheFreeBuilderAheadOfUnmarkedOnes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s := r.scheduler(t, 1)
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}, {Key: "DEV-3"}}, nil)
	p.Order = []string{"DEV-1", "DEV-2", "DEV-3"}
	s.d.Plan = p
	markFirst(t, r, "DEV-3", false)
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-3") || l.inflight["DEV-1"] || l.inflight["DEV-2"] {
		t.Fatalf("building %v, want DEV-3 alone, marked first", l.inflight)
	}
	if !l.queued["DEV-1"] || !l.queued["DEV-2"] {
		t.Errorf("queued %v, want DEV-1 and DEV-2 waiting for a builder", l.queued)
	}
}

// A cleared mark puts the ticket back in the plan's order.
func TestAClearedMarkLeavesThePlansOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s := r.scheduler(t, 1)
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}, {Key: "DEV-3"}}, nil)
	p.Order = []string{"DEV-1", "DEV-2", "DEV-3"}
	s.d.Plan = p
	markFirst(t, r, "DEV-2", false)
	markFirst(t, r, "DEV-2", true)
	l := newLoop()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-1") || l.inflight["DEV-2"] {
		t.Fatalf("building %v, want DEV-1, first in the plan, its mark cleared from DEV-2", l.inflight)
	}
}

// A marked ticket still waits for what the plan makes it wait for (a
// blocker's merge, its conflict set, a contract it consumes that is not
// frozen yet), and while it waits an unmarked ticket takes the free
// builder. links are the ticket surfaces recorded for the run's api
// contract, none frozen.
func TestAMarkedTicketStillWaitsForThePlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		ticket plan.Ticket
		other  plan.Ticket
		links  map[string]string
	}{
		{"a blocker's merge", plan.Ticket{Key: "DEV-3", BuildsOn: []string{"DEV-4"}}, plan.Ticket{Key: "DEV-4"}, nil},
		{"its conflict set", plan.Ticket{Key: "DEV-3", Produces: []string{"s"}}, plan.Ticket{Key: "DEV-4", Produces: []string{"s"}}, nil},
		{"a contract not frozen yet", plan.Ticket{Key: "DEV-3"}, plan.Ticket{Key: "DEV-4"},
			map[string]string{"DEV-4": store.RelProduces, "DEV-3": store.RelConsumes}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1", "DEV-3")
			s := r.scheduler(t, 2)
			p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}},
				[]plan.Ticket{{Key: "DEV-1"}, tc.ticket, tc.other}, nil)
			p.Order = []string{"DEV-4", "DEV-1", "DEV-3"}
			s.d.Plan = p
			if tc.links != nil {
				r.apiSurface(t, tc.links)
			}
			markFirst(t, r, "DEV-3", false)
			l := newLoop()
			// DEV-4 builds already, on one of the two builders.
			l.seen["DEV-4"], l.inflight["DEV-4"] = true, true
			if err := s.launchReady(ctx, l); err != nil {
				t.Fatal(err)
			}
			if l.inflight["DEV-3"] {
				t.Fatalf("DEV-3 started though it waits for %s", tc.name)
			}
			if !startedIn(t, l, "DEV-1") {
				t.Fatalf("building %v, want DEV-1 on the free builder while DEV-3 waits", l.inflight)
			}
		})
	}
}

// The control for the contract case above: once the contract DEV-3
// consumes is frozen, nothing holds it, and being marked first it takes
// the free builder ahead of DEV-1.
func TestAMarkedTicketWhoseContractIsFrozenTakesTheBuilder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-3")
	s := r.scheduler(t, 2)
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-3"}, {Key: "DEV-4"}}, nil)
	p.Order = []string{"DEV-4", "DEV-1", "DEV-3"}
	s.d.Plan = p
	r.apiSurface(t, map[string]string{"DEV-4": store.RelProduces, "DEV-3": store.RelConsumes})
	cv, err := r.store.ProposeContract(ctx, r.runID, "api", "architect", "GET /api returns JSON")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", cv.Version); err != nil {
		t.Fatal(err)
	}
	markFirst(t, r, "DEV-3", false)
	l := newLoop()
	l.seen["DEV-4"], l.inflight["DEV-4"] = true, true
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if !startedIn(t, l, "DEV-3") || l.inflight["DEV-1"] {
		t.Fatalf("building %v, want DEV-3, marked first, its contract frozen", l.inflight)
	}
}
