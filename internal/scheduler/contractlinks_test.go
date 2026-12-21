package scheduler

import (
	"context"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// contractPlan is DEV-1 writing the api contract and DEV-2 using it, a
// contract wait and nothing else.
func contractPlan() plan.Plan {
	return plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"api/"}, Contract: "docs/api.md"}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}}}, nil)
}

// consumerStartsOnFreeze runs s with DEV-1 building and held there, and
// fails unless DEV-2 waits while the api contract is unfrozen and starts
// once it is frozen, with DEV-1 still unmerged.
func consumerStartsOnFreeze(t *testing.T, r *rig, s *Scheduler) {
	t.Helper()
	ctx := context.Background()
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.builder.hold = true
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want the producer", got)
	}
	passes(t, r, 5)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started with the contract not frozen", key)
	default:
	}
	if _, err := r.store.ProposeContract(ctx, r.runID, "api", "builder-DEV-1", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", 1); err != nil {
		t.Fatal(err)
	}
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want the consumer once the contract froze", got)
	}
	if len(r.sandboxes.merged) != 0 {
		t.Errorf("merged %q before the consumer started, want it started while the producer is unmerged", r.sandboxes.merged)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A plan whose only wait is on a contract writes no tracker blocks
// link, and its consumer starts once the contract is frozen, not after the
// producer merges. The links the plan asks for are written to the tracker
// as afm's run start does, so one written would list DEV-2 as blocked.
func TestAContractWaitWritesNoBlocksLinkAndEndsAtTheFreeze(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	p := contractPlan()
	write, _ := p.OrderToLink()
	for _, o := range write {
		if err := r.tracker.Link(context.Background(), o.Blocker, o.Ticket, "blocks"); err != nil {
			t.Fatal(err)
		}
	}
	if links := r.tracker.linksMade(); len(links) != 0 {
		t.Fatalf("tracker links written = %q, want none for a contract wait", links)
	}
	consumerStartsOnFreeze(t, r, r.planned(t, 2, p))
}

// A blocks link afm wrote for a contract wait, as v0.1.114 did,
// is known by the reason the plan recorded and not read back as a blocker,
// so the consumer still starts at the freeze.
func TestAfmsContractLinkIsNotReadBackAsABlocker(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	p := contractPlan()
	p.OrderLinks = []plan.OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Why: "DEV-2 uses the api contract, which DEV-1 writes"}}
	if err := r.tracker.Link(context.Background(), "DEV-1", "DEV-2", "blocks"); err != nil {
		t.Fatal(err)
	}
	r.tracker.link("DEV-2", "DEV-1")
	consumerStartsOnFreeze(t, r, r.planned(t, 2, p))
}

// A later run of the epic, whose own plan wrote no link, still
// knows the link an earlier run wrote for the contract wait, carried in
// its plan when the run starts, so the consumer starts at the freeze.
func TestALaterRunDoesNotReadAnEarlierRunsContractLink(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	p := contractPlan()
	p.EarlierContractLinks = []plan.OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Why: "DEV-2 uses the api contract, which DEV-1 writes"}}
	if err := r.tracker.Link(context.Background(), "DEV-1", "DEV-2", "blocks"); err != nil {
		t.Fatal(err)
	}
	r.tracker.link("DEV-2", "DEV-1")
	consumerStartsOnFreeze(t, r, r.planned(t, 2, p))
}

// linkKeepingJoiner places each joining ticket in its plan as the planner
// does, keeping the links the plan records.
type linkKeepingJoiner struct {
	mu sync.Mutex
	p  plan.Plan
}

func (j *linkKeepingJoiner) Join(_ context.Context, t tracker.Ticket, dependsOn, _ []string) (Joined, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var ts []plan.Ticket
	for _, e := range j.p.Tickets {
		ts = append(ts, e.Ticket)
	}
	out := plan.Derive(j.p.Surfaces, append(ts, plan.Ticket{Key: t.Key, DependsOn: dependsOn}), nil)
	out.OrderLinks, out.EarlierContractLinks = j.p.OrderLinks, j.p.EarlierContractLinks
	j.p = out
	return Joined{Plan: out}, nil
}

// A ticket joining the run mid-build leaves the consumer's wait a
// contract wait: the joined plan the scheduler takes still knows the link
// an earlier run wrote, so the consumer starts at the freeze.
func TestAfterAJoinAnEarlierRunsContractLinkIsStillNotABlocker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := contractPlan()
	p.EarlierContractLinks = []plan.OrderLink{{Blocker: "DEV-1", Ticket: "DEV-2", Why: "DEV-2 uses the api contract, which DEV-1 writes"}}
	if err := r.tracker.Link(ctx, "DEV-1", "DEV-2", "blocks"); err != nil {
		t.Fatal(err)
	}
	r.tracker.link("DEV-2", "DEV-1")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.builder.hold = true
	s := r.planned(t, 3, p)
	s.d.Joiner, s.cfg.Epic = &linkKeepingJoiner{p: p}, "XY-4576"
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want the producer", got)
	}
	r.tracker.add(readyTicket("DEV-3"))
	waitFor(t, "DEV-3 to join", func() bool { return joinedEvents(t, r)["DEV-3"] != "" })
	if got := started(t, r); got != "DEV-3" {
		t.Fatalf("build after the join = %s, want DEV-3", got)
	}
	if _, err := r.store.ProposeContract(ctx, r.runID, "api", "builder-DEV-1", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", 1); err != nil {
		t.Fatal(err)
	}
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("build after the freeze = %s, want the consumer", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The same link written by a person, which the plan has no record
// of afm writing, is still a blocker: the consumer does not start while
// the producer is unmerged, frozen contract or not.
func TestAPersonsBlocksLinkIsStillABlocker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	if err := r.tracker.Link(ctx, "DEV-1", "DEV-2", "blocks"); err != nil {
		t.Fatal(err)
	}
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.builder.hold = true
	done := runAsync(ctx, r.planned(t, 2, contractPlan()))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want the producer", got)
	}
	if _, err := r.store.ProposeContract(ctx, r.runID, "api", "builder-DEV-1", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", 1); err != nil {
		t.Fatal(err)
	}
	passes(t, r, 5)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started though a person's link blocks it", key)
	default:
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
