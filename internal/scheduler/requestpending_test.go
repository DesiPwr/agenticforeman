package scheduler

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A move to the ticket a pending request would file waits for
// that ticket to exist, even once its own answer is given, and then moves
// the criterion to it by its key.
func TestAMoveToAPendingRequestsTicketWaitsForItsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4876", Title: "Chargebacks", Description: srcDesc, Status: "Todo"})
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, rg.store
	follow := fileReq(t, rg, decision.Request{Ticket: "XY-4876", Summary: "Search route", Criteria: []string{"Search finds statements"}, ProposedBy: "qa"})
	move := fileReq(t, rg, decision.Request{Ticket: "XY-4876", Summary: "Move search", Criterion: moving,
		MoveTo: []string{strconv.FormatInt(follow, 10)}, ProposedBy: "qa"})

	answerReq(t, rg, move, "1")
	s.applyRequests(ctx, newLoop())
	if d := decisionOf(t, rg, move); !d.AppliedAt.IsZero() || d.State != store.PersonDecisionAnswered {
		t.Fatalf("move = %+v, want it answered and waiting for decision %d's ticket", d, follow)
	}
	if got := tracker.CriteriaItems(read("XY-4876").Description); len(got) != 2 {
		t.Fatalf("XY-4876 criteria = %q, want both kept while the move waits", got)
	}

	answerReq(t, rg, follow, "1")
	s.applyRequests(ctx, newLoop())
	filed, err := decision.FiledTicket(ctx, rg.store, follow)
	if err != nil || filed == "" {
		t.Fatalf("decision %d filed %q, %v; want its ticket", follow, filed, err)
	}
	if d := decisionOf(t, rg, move); d.AppliedAt.IsZero() {
		t.Fatalf("move = %+v, want it applied once %s exists", d, filed)
	}
	got := tracker.CriteriaItems(read(filed).Description)
	if !slices.ContainsFunc(got, func(c string) bool { return tracker.SameCriterion(c, moving) }) {
		t.Errorf("%s criteria = %q, want the moved criterion", filed, got)
	}
	if st := rg.applySteps(t, "XY-4876")[StepMoved]; !strings.Contains(st.Detail, filed) {
		t.Errorf("moved step = %+v, want it to name %s", st, filed)
	}
}

// A move to a pending request that is then rejected has nothing to move
// to: it fails with why, open again for its person, and its source keeps
// the criterion.
func TestAMoveToARejectedRequestsTicketFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4876", Title: "Chargebacks", Description: srcDesc, Status: "Todo"})
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, rg.store
	follow := fileReq(t, rg, decision.Request{Ticket: "XY-4876", Summary: "Search route", Criteria: []string{"Search finds statements"}})
	move := fileReq(t, rg, decision.Request{Ticket: "XY-4876", Summary: "Move search", Criterion: moving, MoveTo: []string{strconv.FormatInt(follow, 10)}})
	answerReq(t, rg, follow, "2")
	answerReq(t, rg, move, "1")
	s.applyRequests(ctx, newLoop())
	d := decisionOf(t, rg, move)
	if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, "files no ticket") {
		t.Errorf("move = %+v, want it open again saying decision %d files no ticket", d, follow)
	}
	if got := tracker.CriteriaItems(read("XY-4876").Description); len(got) != 2 {
		t.Errorf("XY-4876 criteria = %q, want both kept", got)
	}
}

// The conductor answers the hub's ask for keys from the tracker: a key it
// reads passes, one it cannot is named with why, and each ask is answered
// once.
func TestTheConductorReadsTheKeysAMoveNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, _ := cmdTracker(t, fakeCmdTicket{Key: "XY-4080", Title: "Search", Description: dstDesc, Status: "Todo"})
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker = ct
	asked, err := decision.AskKeys(ctx, rg.store, rg.runID, "XY-4876", "builder-XY-4876", []string{"XY-4080", "XY-9999"})
	if err != nil {
		t.Fatal(err)
	}
	s.readAskedKeys(ctx)
	got, ok, err := decision.KeysAnswer(ctx, rg.store, rg.runID, asked)
	if err != nil || !ok {
		t.Fatalf("answer = %v, %v; want one", ok, err)
	}
	if len(got.Unreadable) != 1 || got.Unreadable[0].Key != "XY-9999" || got.Unreadable[0].Why == "" {
		t.Errorf("unreadable = %+v, want XY-9999 alone, with why", got.Unreadable)
	}
	s.readAskedKeys(ctx)
	if evs, err := rg.store.ListKindEvents(ctx, rg.runID, decision.EventKeysRead); err != nil || len(evs) != 1 {
		t.Errorf("answers = %d, %v; want the ask answered once", len(evs), err)
	}
}

func fileReq(t *testing.T, rg *rig, r decision.Request) int64 {
	t.Helper()
	d, err := decision.FileRequest(context.Background(), rg.store, rg.runID, r)
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

func answerReq(t *testing.T, rg *rig, id int64, choice string) {
	t.Helper()
	if _, err := decision.Answer(context.Background(), rg.store, id, choice, "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
}

func decisionOf(t *testing.T, rg *rig, id int64) store.PersonDecision {
	t.Helper()
	d, err := rg.store.PersonDecisionByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
