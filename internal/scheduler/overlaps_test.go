package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// overlapRig is a rig whose pull requests wait for a person to merge them,
// XY-1 producing surface and XY-2 consuming it, as both the store and the
// plan record, with a base branch at b1. Blockers are XY-0's on the two.
func overlapRig(t *testing.T, additive bool, blocker bool) (*rig, *fakeBases, *Scheduler) {
	t.Helper()
	ctx := context.Background()
	keys := []string{"XY-1", "XY-2"}
	r := newRig(t, keys...)
	if blocker {
		r = newRig(t, "XY-0")
		r.tracker.block(readyTicket("XY-1"), "XY-0")
		r.tracker.block(readyTicket("XY-2"), "XY-0")
		keys = append(keys, "XY-0")
	}
	r.shipper.autoMerge = false
	sf := plan.Surface{Name: "web.routes", Paths: []string{"web/routes/"}, Additive: additive}
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: sf.Name, Paths: sf.Paths, Additive: additive}); err != nil {
		t.Fatal(err)
	}
	for key, rel := range map[string]string{"XY-1": store.RelProduces, "XY-2": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: key, Surface: sf.Name, Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	tickets := []plan.Ticket{{Key: "XY-1", Produces: []string{sf.Name}}, {Key: "XY-2", Consumes: []string{sf.Name}}}
	if blocker {
		tickets[0].DependsOn, tickets[1].DependsOn = []string{"XY-0"}, []string{"XY-0"}
		tickets = append(tickets, plan.Ticket{Key: "XY-0"})
	}
	b := newBases("b1")
	s := r.planned(t, len(keys), plan.Derive([]plan.Surface{sf}, tickets, nil))
	s.d.Bases = b
	return r, b, s
}

// screenRig is a case where XY-1 and XY-2 both produce a
// surface held alone, and XY-2 consumes it too, so the rule leaves the pair
// unclassed and XY-2 waits for XY-1. Pull requests wait for a person.
func screenRig(t *testing.T) (*rig, *Scheduler, plan.Plan) {
	t.Helper()
	return screenRigOf(t, false)
}

// screenRigOf is screenRig, with XY-2 blocked by XY-1 in the tracker when
// blocked is set.
func screenRigOf(t *testing.T, blocked bool) (*rig, *Scheduler, plan.Plan) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "XY-1", "XY-2")
	var dependsOn []string
	if blocked {
		r = newRig(t, "XY-1")
		r.tracker.block(readyTicket("XY-2"), "XY-1")
		dependsOn = []string{"XY-1"}
	}
	r.shipper.autoMerge = false
	sf := plan.Surface{Name: "desk.screen", Paths: []string{"web/desk/"}, Design: true}
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: sf.Name, Paths: sf.Paths}); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []store.TicketSurface{
		{TicketKey: "XY-1", Relation: store.RelProduces}, {TicketKey: "XY-2", Relation: store.RelProduces}, {TicketKey: "XY-2", Relation: store.RelConsumes},
	} {
		ts.RunID, ts.Surface = r.runID, sf.Name
		if err := r.store.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatal(err)
		}
	}
	p := plan.Derive([]plan.Surface{sf}, []plan.Ticket{
		{Key: "XY-1", Produces: []string{sf.Name}},
		{Key: "XY-2", Produces: []string{sf.Name}, Consumes: []string{sf.Name}, DependsOn: dependsOn},
	}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SavePlan(ctx, r.runID, string(body)); err != nil {
		t.Fatal(err)
	}
	return r, r.planned(t, 2, p), p
}

// An operator's class of a held pair as additive, recorded while the run
// builds, lets the held ticket start before the other merges.
func TestAnOperatorClassMakesAHeldPairStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, p := screenRig(t)
	done := runAsync(ctx, s)
	if got := started(t, r); got != "XY-1" {
		t.Fatalf("first build = %s, want XY-1", got)
	}
	waitFor(t, "XY-1's pull request", func() bool { _, ok := r.shipper.prOf("XY-1"); return ok })
	// Polled without r.ticket, which fails on a row not saved yet: under
	// load the poll can run before the scheduler records XY-2.
	waitFor(t, "XY-2 held", func() bool {
		tk, err := r.store.GetTicket(ctx, r.runID, "XY-2")
		return err == nil && tk.State == StateQueued
	})
	o := plan.Overlap{Surface: "desk.screen", Tickets: []string{"XY-1", "XY-2"}, Class: plan.OverlapAdditive,
		Why: "each only adds a dialog", Source: plan.OverlapByOperator, By: "ana"}
	classed, err := p.WithOverlap(o)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(classed)
	ob, _ := json.Marshal(o)
	if err := r.store.OverlapClassed(ctx, r.runID, string(body), "XY-1 XY-2", string(ob)); err != nil {
		t.Fatal(err)
	}
	if got := started(t, r); got != "XY-2" {
		t.Fatalf("second build = %s, want XY-2 with XY-1 not merged", got)
	}
	if st := r.ticket(t, "XY-1").State; st == StateDone {
		t.Fatal("XY-1 merged before XY-2 started")
	}
	r.personMerges(t, "XY-1")
	r.mergeOnceOpen(t, "XY-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A tracker blocker still holds a ticket whose overlap with its blocker an
// operator classed additive: it starts only once the blocker merges.
func TestATrackerBlockerStillHoldsAnOperatorClassedPair(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, p := screenRigOf(t, true)
	classed, err := p.WithOverlap(plan.Overlap{Surface: "desk.screen", Tickets: []string{"XY-1", "XY-2"},
		Class: plan.OverlapAdditive, Why: "each only adds a dialog", Source: plan.OverlapByOperator})
	if err != nil {
		t.Fatal(err)
	}
	s.d.Plan = classed
	done := runAsync(ctx, s)
	if got := started(t, r); got != "XY-1" {
		t.Fatalf("first build = %s, want the blocker XY-1", got)
	}
	waitFor(t, "XY-1's pull request", func() bool { _, ok := r.shipper.prOf("XY-1"); return ok })
	select {
	case k := <-r.builder.startedCh:
		t.Fatalf("%s started while its blocker XY-1 is not merged", k)
	case <-time.After(200 * time.Millisecond):
	}
	r.personMerges(t, "XY-1")
	r.tracker.unblock("XY-2")
	if got := started(t, r); got != "XY-2" {
		t.Fatalf("second build = %s, want XY-2 once XY-1 merged", got)
	}
	r.mergeOnceOpen(t, "XY-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Two tickets that only add to one shared surface build
// at once from the base, and both merge, the second after the base it
// conflicts with is merged in and its builder resolves the conflict.
func TestAdditiveOverlapBuildsAtOnceAndSettlesAtMerge(t *testing.T) {
	t.Parallel()
	r, b, s := overlapRig(t, true, false)
	done := runAsync(context.Background(), s)
	got := []string{started(t, r), started(t, r)}
	slices.Sort(got)
	if !slices.Equal(got, []string{"XY-1", "XY-2"}) {
		t.Fatalf("started %v before any merge, want XY-1 and XY-2 at once", got)
	}
	waitFor(t, "both pull requests", func() bool {
		_, one := r.shipper.prOf("XY-1")
		_, two := r.shipper.prOf("XY-2")
		return one && two
	})
	r.personMerges(t, "XY-1")
	b.mu.Lock()
	b.conflicts["XY-2"] = []string{"web/routes/index.ts"}
	b.left["XY-2"] = []string{"web/routes/index.ts"}
	b.mu.Unlock()
	b.move("b2")
	waitFor(t, "the base merged into XY-2", func() bool { return slices.Contains(b.mergedInto(), "XY-2") })
	waitFor(t, "XY-2 back in review", func() bool { return r.ticket(t, "XY-2").State == StateReview })
	r.personMerges(t, "XY-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, k := range []string{"XY-1", "XY-2"} {
		if st := r.ticket(t, k).State; st != StateDone {
			t.Errorf("%s = %q, want done", k, st)
		}
	}
}

// A defining pair still builds in order: the user waits for the definer.
func TestDefiningOverlapStillBuildsInOrder(t *testing.T) {
	t.Parallel()
	r, _, s := overlapRig(t, false, false)
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "XY-1" {
		t.Fatalf("first build = %s, want the definer XY-1", got)
	}
	waitForTicket(t, r, "XY-2", StateQueued, "waiting for XY-1 to merge")
	r.personMerges(t, "XY-1")
	if got := started(t, r); got != "XY-2" {
		t.Fatalf("second build = %s, want XY-2", got)
	}
	r.mergeOnceOpen(t, "XY-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Two tickets overlapping additively and blocked by one ticket both start
// once it merges, rather than one after the other.
func TestAdditivePairWaitingOnOneBlockerStartsTogether(t *testing.T) {
	t.Parallel()
	r, _, s := overlapRig(t, true, true)
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "XY-0" {
		t.Fatalf("first build = %s, want the blocker XY-0", got)
	}
	r.mergeOnceOpen(t, "XY-0")
	r.tracker.unblock("XY-1")
	r.tracker.unblock("XY-2")
	got := []string{started(t, r), started(t, r)}
	slices.Sort(got)
	if !slices.Equal(got, []string{"XY-1", "XY-2"}) {
		t.Fatalf("started %v after XY-0 merged, want XY-1 and XY-2 with neither merged", got)
	}
	r.mergeOnceOpen(t, "XY-1")
	r.mergeOnceOpen(t, "XY-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// An operator's release of a contract wait, recorded while the run builds,
// is taken into the run's plan at its next look, so its merge waits read
// it.
func TestAnOperatorContractReleaseIsTakenIntoTheRunsPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, p := screenRig(t)
	s.setPlan(p, "", "")
	rel := plan.ContractRelease{Ticket: "XY-2", Writer: "XY-1", Why: "it only adds a dialog", By: "ana"}
	released, err := p.WithContractRelease(rel)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(released)
	rb, _ := json.Marshal(rel)
	if err := r.store.ContractWaitReleased(ctx, r.runID, string(body), "XY-2 XY-1", string(rb)); err != nil {
		t.Fatal(err)
	}
	s.applyOverlapClasses(ctx, newLoop())
	if now := s.planNow(); now == nil || !now.ContractReleased("XY-2", "XY-1") || slices.Contains(now.MergesAfter("XY-2"), "XY-1") {
		t.Errorf("plan after the run looked = %+v, want XY-2 released from XY-1", now)
	}
}
