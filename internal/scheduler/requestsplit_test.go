package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A part split off because its
// source needs it builds first, as its order says. Applying the
// split links the new ticket as blocking the source and never the reverse,
// even when the builder named the source among the new ticket's blockers,
// so the tracker lists the new ticket ready, the source waiting for it, and
// no cycle between them.
func TestASplitOffPartBuildsFirstAndTheSourceWaitsForIt(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		r    decision.Request
	}{
		{"as split", decision.Request{Ticket: "XY-4743", Summary: "Orbit producer", Criterion: moving, Order: decision.OrderBefore, ProposedBy: "qa"}},
		{"naming the source as its blocker", decision.Request{Ticket: "XY-4743", Summary: "Orbit producer", Criterion: moving,
			BlockedBy: []string{"XY-4743"}, Order: decision.OrderBefore, ProposedBy: "qa"}},
		{"naming the source as what it blocks", decision.Request{Ticket: "XY-4743", Summary: "Orbit producer", Criterion: moving,
			Blocks: []string{"XY-4743"}, Order: decision.OrderBefore, ProposedBy: "qa"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertSplitBuildsFirst(t, tt.r)
		})
	}
}

// assertSplitBuildsFirst applies r, a split of XY-4743, and checks the
// tracker lists its new ticket ready and XY-4743 waiting for it alone.
func assertSplitBuildsFirst(t *testing.T, r decision.Request) {
	t.Helper()
	ctx := context.Background()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4743", Title: "Screen", Description: srcDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, r)
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	filed := rg.applySteps(t, "XY-4743")[StepFiled].Filed
	if filed == "" {
		t.Fatalf("no ticket filed; steps = %+v", rg.applySteps(t, "XY-4743"))
	}
	if src := read("XY-4743"); slices.Contains(src.Blocks, filed) {
		t.Errorf("XY-4743 blocks %q, want no link from the source to %s", src.Blocks, filed)
	}
	if err := ct.MoveTo(ctx, filed, "Todo"); err != nil {
		t.Fatal(err)
	}
	set, err := ct.ListReady(ctx, tracker.Query{State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(set.Ready, func(tk tracker.Ticket) bool { return tk.Key == filed }) {
		t.Errorf("ready = %+v, want %s ready to build", set.Ready, filed)
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != "XY-4743" || !slices.Equal(set.Blocked[0].By, []string{filed}) {
		t.Errorf("blocked = %+v, want XY-4743 alone, waiting for %s", set.Blocked, filed)
	}
	if got := set.Linked[filed]; len(got) != 0 {
		t.Errorf("%s is blocked by %q, want nothing: a cycle with its source", filed, got)
	}
}

// A request filed while the ticket it moves criteria to was still
// a decision number moves them to that decision's filed ticket, by key.
func TestARequestMovingToADecisionNumberMovesToItsFiledTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: srcDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, rg.store
	if _, err := rg.store.AppendEvent(ctx, store.Event{RunID: rg.runID, Kind: EventDecisionApplied, Subject: "XY-4076",
		Body: `{"decision_id":9053,"ticket":"XY-4076","step":"filed","filed":"XY-4077"}`}); err != nil {
		t.Fatal(err)
	}
	d, err := decision.FileRequest(ctx, rg.store, rg.runID, decision.Request{Ticket: "XY-4076", Summary: "Move search",
		Criterion: moving, MoveTo: []string{"9053"}, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	got := tracker.CriteriaItems(read("XY-4077").Description)
	if len(got) != 2 || !tracker.SameCriterion(got[1], moving) {
		t.Errorf("XY-4077 criteria = %q, want the search criterion moved to it", got)
	}
	if s := rg.applySteps(t, "XY-4076")[StepMoved]; !strings.Contains(s.Detail, "moved to XY-4077") {
		t.Errorf("XY-4076's moved step = %+v, want it to name XY-4077", s)
	}
}
