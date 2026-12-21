package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A criterion split off into a new ticket is
// linked to its source the way the request says it runs. Before the source
// the new ticket blocks it; after it the source blocks the new ticket; with
// nothing said they only relate, so no block the request did not ask for
// holds either ticket up.
func TestASplitIsLinkedToItsSourceAsItsOrderSays(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]splitCase{
		"before the source": {order: decision.OrderBefore, newBlocks: true, splitFirst: true},
		"after the source":  {order: decision.OrderAfter, srcBlocks: true},
		"neither":           {order: decision.OrderNeither, relates: true},
		"nothing said":      {relates: true},
		// Only the order decides: builders named the source in these the
		// wrong way round.
		"blocks the source, no order":     {blocks: []string{"XY-4079"}, relates: true},
		"blocked by the source, no order": {blockedBy: []string{"XY-4079"}, relates: true},
		"after, named a blocker":          {order: decision.OrderAfter, blockedBy: []string{"XY-4079"}, srcBlocks: true},
		"before, named blocked by it":     {order: decision.OrderBefore, blockedBy: []string{"XY-4079"}, newBlocks: true, splitFirst: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.check(t)
		})
	}
}

// splitCase is a split of XY-4079 and how it should be linked.
type splitCase struct {
	order      string
	blocks     []string // as Request.Blocks
	blockedBy  []string // as Request.BlockedBy
	newBlocks  bool     // the new ticket blocks the source
	srcBlocks  bool     // the source blocks the new ticket
	relates    bool
	splitFirst bool // the run reads it as merging before its source
}

// check applies the split and checks its links, how the run reads it, and
// that the criterion left the source.
func (tc splitCase) check(t *testing.T) {
	t.Helper()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4079", Title: "Chargebacks", Description: srcDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4079", Summary: "Search finds chargebacks",
		Criterion: moving, Order: tc.order, Blocks: tc.blocks, BlockedBy: tc.blockedBy, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	filed := rg.applySteps(t, "XY-4079")[StepFiled].Filed
	if filed == "" {
		t.Fatalf("no ticket filed; steps = %+v", rg.applySteps(t, "XY-4079"))
	}
	nt, src := read(filed), read("XY-4079")
	if got := slices.Contains(nt.Blocks, "XY-4079"); got != tc.newBlocks {
		t.Errorf("%s blocks XY-4079 = %v (blocks %q), want %v", filed, got, nt.Blocks, tc.newBlocks)
	}
	if got := slices.Contains(src.Blocks, filed); got != tc.srcBlocks {
		t.Errorf("XY-4079 blocks %s = %v (blocks %q), want %v", filed, got, src.Blocks, tc.srcBlocks)
	}
	if related := slices.Contains(nt.Related, "XY-4079") || slices.Contains(src.Related, filed); related != tc.relates {
		t.Errorf("related = %v (%q, %q), want %v", related, nt.Related, src.Related, tc.relates)
	}
	if n := len(nt.Blocks) + len(src.Blocks); n > 1 {
		t.Errorf("%d block links (%q, %q), want at most one", n, nt.Blocks, src.Blocks)
	}
	if _, first := rg.scheduler(t, 1).splitSources(context.Background())[filed]; first != tc.splitFirst {
		t.Errorf("read as merging before its source = %v, want %v", first, tc.splitFirst)
	}
	if got := tracker.CriteriaItems(src.Description); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4079 criteria = %q, want the split criterion moved off", got)
	}
}

// A split that is a person's step with no code, such as running
// the source's new command against staging once it merges, is filed but
// never joins the run, and the comment on its source says so.
func TestAPersonsStepIsFiledButDoesNotJoinTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4079", Title: "Chargebacks", Description: srcDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4079", Summary: "Run the backfill on staging",
		Criterion: moving, Order: decision.OrderAfter, PersonStep: true, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	filed := rg.applySteps(t, "XY-4079")[StepFiled].Filed
	if filed == "" {
		t.Fatalf("no ticket filed; steps = %+v", rg.applySteps(t, "XY-4079"))
	}
	added, err := rg.store.ListSubjectEvents(ctx, rg.runID, filed, EventTicketAdded)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 {
		t.Errorf("%s added to the run: %+v, want it kept out", filed, added)
	}
	if s := rg.applySteps(t, "XY-4079")[StepPersonStep]; !strings.Contains(s.Detail, filed) {
		t.Errorf("person's step = %+v, want it naming %s", s, filed)
	}
	if !isPersonStep(tracker.Ticket{Description: read(filed).Description}) {
		t.Errorf("%s description = %q, want it marked a person's step", filed, read(filed).Description)
	}
	cs := read("XY-4079").Comments
	if !slices.ContainsFunc(cs, func(c string) bool {
		return strings.Contains(c, filed) && strings.Contains(c, "does not join this run") && strings.Contains(c, "person")
	}) {
		t.Errorf("XY-4079 comments = %q, want one saying %s is a person's step out of the run", cs, filed)
	}
	if !slices.Contains(read("XY-4079").Blocks, filed) {
		t.Errorf("XY-4079 blocks %q, want %s, which runs after it", read("XY-4079").Blocks, filed)
	}
}

// A person's step filed under the run's epic is never taken into the run
// when the epic is listed again.
func TestAPersonsStepUnderTheEpicDoesNotJoin(t *testing.T) {
	t.Parallel()
	r, j, s := joinRig(t, "XY-3508")
	done := runAsync(context.Background(), s)
	started(t, r)
	step := readyTicket("DEV-9")
	step.Description = personStepLine + "\n\n" + step.Description
	r.tracker.add(step)
	r.tracker.add(readyTicket("DEV-2"))
	// DEV-2 joins at the poll that lists DEV-9 too.
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if slices.Contains(j.askedFor(), "DEV-9") || joinedEvents(t, r)["DEV-9"] != "" {
		t.Errorf("asked to join %v, want DEV-9 kept out", j.askedFor())
	}
	if tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-9"); err == nil && tk.State == StateDone {
		t.Errorf("DEV-9 = %q, want it never built", tk.State)
	}
}
