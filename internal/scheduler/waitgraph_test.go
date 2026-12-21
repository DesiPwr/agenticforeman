package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/waitgraph"
)

// In a cycle afm can break, the ticket nearest to merging goes on: an open
// green pull request, then an open one, then one started, then build order
func TestCycleWinnerIsGreenThenOpenThenStarted(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeS}, {Key: "DEV-2", Size: plan.SizeL}}, nil))
	cycle := []waitEdge{{from: "DEV-1", to: "DEV-2", kind: waitSet, surface: "core"}, {from: "DEV-2", to: "DEV-1", kind: waitSet, surface: "core"}}
	green := waitingPR{pr: 2, ci: ciState{said: EventCIPassed}}
	tests := []struct {
		name string
		set  func(l *loop)
		want string
	}{
		{"green passes open", func(l *loop) {
			l.waiting["DEV-1"] = waitingPR{pr: 1}
			l.waiting["DEV-2"] = green
		}, "DEV-2"},
		{"started passes not started", func(l *loop) { l.inflight["DEV-2"] = true }, "DEV-2"},
		{"a paused builder has started", func(l *loop) { l.claimWaits["DEV-2"] = &claimWait{} }, "DEV-2"},
	}
	for _, tc := range tests {
		l := newLoop()
		tc.set(l)
		if e, ok := s.winner(l, cycle); !ok || e.from != tc.want {
			t.Errorf("%s: winner = %+v, want %s's wait ended", tc.name, e, tc.want)
		}
	}
}

// Every wait goes in one graph each poll, tracker blockers among them, and
// the graph is written to the event log for the merge line and afm status
// to read, once per change.
func TestPollRecordsTheWaitGraph(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeS}, {Key: "DEV-2"}, {Key: "DEV-3"}}, nil))
	l := newLoop()
	l.waits["DEV-2"] = BlockerWaitText([]string{"DEV-1"})
	l.blockers["DEV-2"] = []string{"DEV-1"}
	l.inflight["DEV-1"] = true

	s.polled(ctx, l)
	s.polled(ctx, l)

	evs, err := r.store.ListKindEvents(ctx, r.runID, EventWaitGraph)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("%d wait graph events, want 1", len(evs))
	}
	g := WaitGraphOf(evs)
	want := waitgraph.Edge{From: "DEV-2", To: "DEV-1", Kind: waitgraph.Blocker}
	if !g.Has(want) {
		t.Errorf("graph %v, want DEV-2 waiting on its blocker DEV-1", g.Edges())
	}
}

// A cycle refused from the graph is written to the event log with who goes
// on and why.
func TestRefusedWaitIsInTheEventLog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l := upShape(t, "orbit.ledger", []string{"internal/ledger/**"})
	l.waits["XY-4073"] = "waits for a surface it produces"

	s.polled(ctx, l)

	evs, err := r.store.ListKindEvents(ctx, r.runID, EventWaitRefused)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Subject != "XY-4073" || !strings.Contains(evs[0].Body, "XY-4073 gets the lease") {
		t.Fatalf("refused waits %+v, want one saying XY-4073 goes on", evs)
	}
	g := WaitGraphOf(mustEvents(t, r, EventWaitGraph))
	if c := g.Cycle(); c != nil {
		t.Errorf("graph holds a cycle: %v", c)
	}
}

// The plan says DEV-2 waits for DEV-1 to merge, and the tracker says DEV-2
// blocks DEV-1: before the wait graph, DEV-2 was held waiting for DEV-1
// and DEV-1 for its blocker, and the run ended with every ticket held. The
// graph refuses DEV-2's hold, as it closes a cycle afm can end, so DEV-2
// goes on, builds and merges before the run ends.
func TestARunDoesNotEndHeldWhenAHoldClosesACycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	r.tracker.block(readyTicket("DEV-1"), "DEV-2")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}}}, nil)

	if err := finish(t, runAsync(ctx, r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}

	tk, err := r.store.GetTicket(ctx, r.runID, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	if tk.State != StateDone {
		t.Errorf("DEV-2 is %s (%s), want done: its hold closed a cycle and it should have gone on", tk.State, tk.Waits)
	}
	evs := mustEvents(t, r, EventWaitRefused)
	if len(evs) == 0 || evs[0].Subject != "DEV-2" || !strings.Contains(evs[0].Body, "DEV-2 goes on without waiting for DEV-1 to merge") {
		t.Errorf("refused waits %+v, want DEV-2 going on", evs)
	}
}

// A cycle of tracker blockers alone afm cannot end: its ticket is held for
// a person in the graph, never shown free to move, and afm status says so.
func TestACycleOfBlockersIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}}, nil))
	l := newLoop()
	for k, by := range map[string]string{"DEV-1": "DEV-2", "DEV-2": "DEV-1"} {
		l.waits[k] = BlockerWaitText([]string{by})
		l.blockers[k] = []string{by}
	}

	s.polled(ctx, l)

	g := WaitGraphOf(mustEvents(t, r, EventWaitGraph))
	if got := g.Movable([]string{"DEV-1", "DEV-2"}); len(got) != 0 {
		t.Errorf("movable %v, want none: a cycle of blockers waits for a person", got)
	}
	tickets := []store.Ticket{{Key: "DEV-1", Waits: l.waits["DEV-1"]}, {Key: "DEV-2", Waits: l.waits["DEV-2"]}}
	if got := FormatWaitPaths(g, tickets); !strings.Contains(got, "DEV-2  held for a person: DEV-2 waits for its blocker DEV-1, which waits for its blocker DEV-2") {
		t.Errorf("paths %q, want DEV-2 held for a person", got)
	}
}

// As a run would end, a ticket the wait graph shows free to move, but that
// the scheduler still holds for another ticket, goes on.
func TestFreeInTheGraphGoesOnAtTheEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}}}, nil))
	l := newLoop()
	l.known["DEV-1"] = readyTicket("DEV-1")
	l.waits["DEV-2"] = MergeWaitText([]string{"DEV-1"})
	l.graph = waitgraph.New()

	if !s.freeHeld(ctx, l) {
		t.Fatal("DEV-2 did not go on though the graph shows it waits on no ticket")
	}
	if !l.holdWins["DEV-2"]["DEV-1"] {
		t.Errorf("hold wins %v, want DEV-2 past its wait for DEV-1", l.holdWins)
	}

	l = newLoop()
	l.known["DEV-1"] = readyTicket("DEV-1")
	l.waits["DEV-2"] = MergeWaitText([]string{"DEV-1"})
	l.graph = waitgraph.New()
	l.graph.Add(waitgraph.Edge{From: "DEV-2", To: "DEV-1", Kind: waitgraph.Hold})
	if s.freeHeld(ctx, l) {
		t.Error("DEV-2 went on though the graph shows it waits for DEV-1")
	}
}

// A consumer held until its producer's pull request merges, as the
// contract it uses was never frozen, waits in the graph like any other
// hold: afm status shows its path, and once afm lets it go on to break a
// cycle it no longer waits for that merge.
func TestAContractMergeHoldIsInTheWaitGraph(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"internal/api/**"}}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}}}, nil)
	s := r.planned(t, 2, p)
	r.linkSurface(t, "api", []string{"internal/api/**"}, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	l := newLoop()
	l.known["DEV-1"], l.known["DEV-2"] = readyTicket("DEV-1"), readyTicket("DEV-2")
	l.waiting["DEV-1"] = waitingPR{pr: 1, t: readyTicket("DEV-1")}
	if s.contractsFrozen(ctx, l, "DEV-2") {
		t.Fatal("DEV-2 may start; the shape needs it held for DEV-1's merge")
	}
	if p.WaitsFor("DEV-2") != nil {
		t.Fatalf("the plan says DEV-2 waits for %v; the hold must come from the contract alone", p.WaitsFor("DEV-2"))
	}

	s.polled(ctx, l)

	g := WaitGraphOf(mustEvents(t, r, EventWaitGraph))
	if !g.Has(waitgraph.Edge{From: "DEV-2", To: "DEV-1", Kind: waitgraph.Hold}) {
		t.Fatalf("graph %v, want DEV-2 held for DEV-1's merge", g.Edges())
	}
	tickets := []store.Ticket{{Key: "DEV-2", Waits: MergeWaitText([]string{"DEV-1"})}}
	if got := FormatWaitPaths(g, tickets); !strings.Contains(got, "DEV-2  DEV-2 waits for DEV-1 to merge") {
		t.Errorf("paths %q, want DEV-2's wait for DEV-1", got)
	}

	goesPast(l.holdWins, "DEV-2", "DEV-1")
	if !s.contractsFrozen(ctx, l, "DEV-2") {
		t.Error("DEV-2 still held for DEV-1's merge after afm let it go on")
	}
}

func mustEvents(t *testing.T, r *rig, kind string) []store.Event {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, kind)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// afm status shows each waiting ticket's wait as a path through the graph.
func TestWaitPathsText(t *testing.T) {
	t.Parallel()
	g := waitgraph.New()
	g.Add(waitgraph.Edge{From: "DEV-3", To: "DEV-2", Kind: waitgraph.Lease, Says: "waits for DEV-2's lease on api"})
	g.Add(waitgraph.Edge{From: "DEV-2", To: "DEV-1", Kind: waitgraph.Hold, Says: "waits for DEV-1 to merge"})
	tickets := []store.Ticket{{Key: "DEV-1", State: StateBuilding}, {Key: "DEV-2", State: StateHeld, Waits: "x"}, {Key: "DEV-3", State: StateQueued, Waits: "y"}}
	got := FormatWaitPaths(g, tickets)
	for _, want := range []string{
		"Wait graph:",
		"DEV-2  DEV-2 waits for DEV-1 to merge",
		"DEV-3  DEV-3 waits for DEV-2's lease on api, which waits for DEV-1 to merge",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("paths %q, want %q", got, want)
		}
	}
	if FormatWaitPaths(waitgraph.New(), tickets) != "" {
		t.Error("an empty graph shows paths")
	}
}
