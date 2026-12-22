package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// approvedFix answers the red main's decision with a yes, so the fix
// BILL-1 is created and its run started, and returns that run.
func (f *repairFixture) approvedFix(t *testing.T) int64 {
	t.Helper()
	ctx := context.Background()
	f.b.repairBases(ctx)
	d := f.repairDecision(t)
	if _, err := f.b.AnswerDecision(ctx, d.Decision, api.AnswerOptions{Option: "1", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	return <-f.starts.runs
}

// A fix a person took over (its builder's decision answered "fix it by
// hand", which parks it, or the fix dropped, closed or held by an operator)
// no longer holds the repo's other tickets, while one still building
// does. The repair stays open, and its line says the base is red and a
// person is fixing it by hand.
func TestAFixTakenOverByHandNoLongerHoldsTheRepo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		fix   store.Ticket
		holds bool
	}{
		{"building", store.Ticket{State: scheduler.StateBuilding}, true},
		{"stalled", store.Ticket{State: scheduler.StateStalled}, true},
		{"parked by its fix-by-hand decision", store.Ticket{State: scheduler.StateHeld, Waits: scheduler.ParkedWaits(4, 2, "BILL-1")}, false},
		{"dropped", store.Ticket{State: scheduler.StateDropped, Waits: scheduler.OperatorDroppedWaits("naresh", "fixing it by hand")}, false},
		{"closed", store.Ticket{State: scheduler.StateClosed}, false},
		{"held by an operator", store.Ticket{State: scheduler.StateHeld, Waits: scheduler.OperatorHeldWaits("naresh", "mine now")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkFixHolds(t, tt.fix, tt.holds)
		})
	}
}

// checkFixHolds saves the fix BILL-1 as fix in its run and checks whether
// it holds DEV-29 behind it, and what the epic page's line says.
func checkFixHolds(t *testing.T, fix store.Ticket, holds bool) {
	t.Helper()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	fix.RunID, fix.Key = f.approvedFix(t), "BILL-1"
	if err := f.st.SaveTicket(ctx, fix); err != nil {
		t.Fatal(err)
	}
	f.b.repairBases(ctx)
	why, err := repairGate{st: f.st, runID: f.run.ID}.FixFirst(ctx, "DEV-29")
	if err != nil {
		t.Fatal(err)
	}
	if held := why != ""; held != holds {
		t.Errorf("DEV-29's wait = %q; want held %v", why, holds)
	}
	want := "o/r: main is red since DEV-28 #8 as mh8, fix: BILL-1"
	if !holds {
		want += ", taken over: a person is fixing it by hand"
	}
	if got := f.repairLines(t); !slices.Equal(got, []string{want}) {
		t.Errorf("epic page repairs = %q, want %q", got, want)
	}
}

// A fix resumed into a new run is followed there: taken over in that run,
// it no longer holds the repo.
func TestAFixMovedToAnotherRunIsFollowed(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	fixRun := f.approvedFix(t)
	next, err := f.st.CreateRun(ctx, store.Run{Epic: fixtureEpic, StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: fixRun, Key: "BILL-1", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.MoveTicket(ctx, fixRun, "BILL-1", scheduler.StateMoved, next.ID); err != nil {
		t.Fatal(err)
	}
	gate := repairGate{st: f.st, runID: f.run.ID}
	if why, err := gate.FixFirst(ctx, "DEV-29"); err != nil || why == "" {
		t.Errorf("DEV-29's wait with the fix moved and not yet built = %q, %v; want it held", why, err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: next.ID, Key: "BILL-1", State: scheduler.StateDropped}); err != nil {
		t.Fatal(err)
	}
	if why, err := gate.FixFirst(ctx, "DEV-29"); err != nil || why != "" {
		t.Errorf("DEV-29's wait with the moved fix dropped = %q, %v; want none", why, err)
	}
}

// An operator's afm repair release lets a repo's tickets start while its
// base stays red, recorded naming who and why; the repair stays open until
// the base is green. A repo with no repair under way is refused.
func TestReleasingARepairLetsTheRepoStart(t *testing.T) {
	t.Parallel()
	f := newRepairFixture(t, fixReply)
	ctx := context.Background()
	f.approvedFix(t)
	gate := repairGate{st: f.st, runID: f.run.ID}
	if why, _ := gate.FixFirst(ctx, "DEV-29"); why == "" {
		t.Fatal("DEV-29 is not held behind the fix before the release")
	}
	if _, err := f.b.ReleaseRepair(ctx, "o/x", api.RepairReleaseOptions{By: "naresh", Reason: "no repair"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("releasing a repo with no repair = %v, want not found", err)
	}
	res, err := f.b.ReleaseRepair(ctx, "O/R", api.RepairReleaseOptions{By: "naresh", Reason: "a branch-level gate no ticket can fix"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Repo != "o/r" || res.Base != "main" || res.Fix != "BILL-1" || res.By != "naresh" {
		t.Errorf("release = %+v, want o/r's main and its fix BILL-1 released by naresh", res)
	}
	if why, err := gate.FixFirst(ctx, "DEV-29"); err != nil || why != "" {
		t.Errorf("DEV-29's wait after the release = %q, %v; want none", why, err)
	}
	evs, err := f.st.ListKindEvents(ctx, f.run.ID, EventRepairReleased)
	if err != nil || len(evs) != 1 {
		t.Fatalf("release events = %+v, %v; want one", evs, err)
	}
	var body repairRelease
	if err := json.Unmarshal([]byte(evs[0].Body), &body); err != nil || body.By != "naresh" || body.Reason != "a branch-level gate no ticket can fix" {
		t.Errorf("release event = %s (%v), want it naming naresh and the reason", evs[0].Body, err)
	}
	f.b.repairBases(ctx)
	want := "o/r: main is red since DEV-28 #8 as mh8, fix: BILL-1, released by naresh (a branch-level gate no ticket can fix): a person is fixing it by hand"
	if got := f.repairLines(t); !slices.Equal(got, []string{want}) {
		t.Errorf("epic page repairs = %q, want %q", got, want)
	}
	if _, err := f.b.ReleaseRepair(ctx, "o/r", api.RepairReleaseOptions{By: "naresh", Reason: "again"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("releasing it twice = %v, want a conflict", err)
	}
	f.assertGreenEndsIt(t, gate)
	if _, err := f.b.ReleaseRepair(ctx, "o/r", api.RepairReleaseOptions{By: "naresh", Reason: "green"}); !strings.Contains(errString(err), "no repair") {
		t.Errorf("releasing once green = %v, want no repair under way", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
