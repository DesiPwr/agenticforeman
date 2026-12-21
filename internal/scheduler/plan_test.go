package scheduler

import (
	"context"
	"fmt"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

func (r *rig) planned(t *testing.T, builders int, p plan.Plan) *Scheduler {
	t.Helper()
	s := r.scheduler(t, builders)
	s.d.Plan = p
	return s
}

func TestBuildsInThePlansOrder(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeL}, {Key: "DEV-2", Size: plan.SizeM}, {Key: "DEV-3", Size: plan.SizeS}}, nil)
	if err := finish(t, runAsync(context.Background(), r.planned(t, 1, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var got []string
	for _, req := range r.builder.starts {
		got = append(got, keyOf(req.Dir))
	}
	if len(got) != 3 || got[0] != "DEV-3" || got[1] != "DEV-2" || got[2] != "DEV-1" {
		t.Errorf("built %v, want the plan's order DEV-3, DEV-2, DEV-1", got)
	}
}

func TestConflictSetNeverBuildsTogether(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	r.builder.hold = true
	done := runAsync(ctx, r.planned(t, 2, p))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	passes(t, r, 10)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started beside DEV-1, its conflict set", key)
	default:
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.builder.maxSeen != 1 || len(r.builder.starts) != 2 {
		t.Errorf("%d at once, %d built; want 1 at once, both built", r.builder.maxSeen, len(r.builder.starts))
	}
}

// buildsAtOnce runs the plan with a builder for each ticket and reports
// how many built at the same time.
func buildsAtOnce(t *testing.T, keys []string, p plan.Plan) int {
	t.Helper()
	r := newRig(t, keys...)
	r.builder.hold = true
	done := runAsync(context.Background(), r.planned(t, len(keys), p))
	for range keys {
		started(t, r)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return r.builder.maxSeen
}

func TestProducersOfOnlyAnAdditiveSurfaceBuildAtOnce(t *testing.T) {
	t.Parallel()
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Additive: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	if n := buildsAtOnce(t, []string{"DEV-1", "DEV-2"}, p); n != 2 {
		t.Errorf("%d built at once, want both", n)
	}
}

// Eight tickets each adding their own test files to one
// additive tests surface all start at once.
func TestEightTestFileTicketsStartAtOnce(t *testing.T) {
	t.Parallel()
	surfaces := []plan.Surface{{Name: "tests.integration-orbit", Paths: []string{"tests/integration/orbit/**"}, Additive: true}}
	var keys []string
	var tickets []plan.Ticket
	for i := 1; i <= 8; i++ {
		k := fmt.Sprintf("DEV-%d", i)
		keys = append(keys, k)
		tickets = append(tickets, plan.Ticket{Key: k, Produces: []string{"tests.integration-orbit"}})
	}
	if n := buildsAtOnce(t, keys, plan.Derive(surfaces, tickets, nil)); n != 8 {
		t.Errorf("%d built at once, want all 8", n)
	}
}

func TestTicketNotInThePlanIsNotBuilt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-7")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}}, nil)
	if err := finish(t, runAsync(context.Background(), r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || keyOf(r.builder.starts[0].Dir) != "DEV-1" {
		t.Errorf("built %d tickets, want only the planned DEV-1", len(r.builder.starts))
	}
	if got := r.ticket(t, "DEV-7").State; got != StateHeld {
		t.Errorf("DEV-7 = %q, want held until it is planned and approved", got)
	}
}

func TestPlanHeldTicketIsNotBuilt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}}, nil)
	p.Hold("DEV-2", "a person was asked")
	if err := finish(t, runAsync(context.Background(), r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || keyOf(r.builder.starts[0].Dir) != "DEV-1" {
		t.Errorf("built %d tickets, want only DEV-1", len(r.builder.starts))
	}
	if got := r.ticket(t, "DEV-2").State; got != StateHeld {
		t.Errorf("DEV-2 = %q, want held", got)
	}
}

// The plan said two tickets never build at once, as both change one
// surface's design, yet one started while the other's pull request was
// still open, and was built on a base that moved under it when that
// merged. A ticket of a conflict set
// waits for the other's pull request to merge or close, saying so in its
// status.
func TestConflictSetWaitsForTheOthersOpenPullRequest(t *testing.T) {
	t.Parallel()
	for _, ends := range []string{"merged", "closed"} {
		t.Run(ends, func(t *testing.T) { checkConflictSetWaitsForPR(t, ends) })
	}
}

func checkConflictSetWaitsForPR(t *testing.T, ends string) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	done := runAsync(context.Background(), r.planned(t, 2, p))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	waitFor(t, "DEV-1's pull request", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	waitForTicket(t, r, "DEV-2", StateQueued, "waits for DEV-1: they share the surface s (a conflict set)")
	passes(t, r, 5)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started while DEV-1's pull request, in its conflict set, was open", key)
	default:
	}
	if ends == "merged" {
		r.shipper.merge("DEV-1")
	} else {
		r.shipper.close("DEV-1")
	}
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once DEV-1's pull request %s", got, ends)
	}
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
