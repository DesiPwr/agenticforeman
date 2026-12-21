package app

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Afm plan --ready-state plans from the state given, even on a
// server whose pack names another ready state; left out, the pack's is
// used, as before.
func TestAGivenReadyStateBeatsThePacks(t *testing.T) {
	t.Parallel()
	custom := pack.Pack{Dir: "/packs/acme", Tracker: pack.Tracker{Kind: pack.KindCommand},
		Statuses: pack.Statuses{Ready: "To Do", Building: "Doing", Review: "Code Review", Done: "Closed"}}
	for _, tt := range []struct {
		given bool
		want  string
	}{{true, "In Progress"}, {false, "To Do"}} {
		f := newBackendFixture(t)
		f.b.cfg.Pack = custom
		var got cli.PlanOptions
		f.b.plan = func(_ context.Context, o cli.PlanOptions, _ io.Writer) error { got = o; return nil }
		o := cli.PlanOptions{Mode: cli.PlanMake, Project: "P", ReadyState: "In Progress", ReadyStateGiven: tt.given}
		if _, err := f.b.Plan(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		if got.ReadyState != tt.want || got.RunReadyState != "To Do" || got.InProgressState != "Doing" {
			t.Errorf("given %v: planned from %q, run ready %q, in progress %q; want %q, To Do, Doing",
				tt.given, got.ReadyState, got.RunReadyState, got.InProgressState, tt.want)
		}
	}
}

// A picked ticket left in progress, as afm drop leaves one, is planned
// when no live run holds it, and moved back to the ready state the run
// lists, so nobody moves it by hand. One a running run holds is still
// left out, and left where it is.
func TestAnInProgressTicketNoRunHoldsIsPlanned(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	p, status := planInProgress(t, st, "T-1", "T-3")
	if !slices.Equal(p.Order, []string{"T-1", "T-3"}) || len(p.LeftOut) != 0 || status != "Todo" {
		t.Errorf("planned %v, left out %+v, T-3 in %q; want T-1 and T-3, T-3 moved back to Todo", p.Order, p.LeftOut, status)
	}
}

func TestAnInProgressTicketARunningRunHoldsIsLeftOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "T-3", State: scheduler.StateBuilding}); err != nil {
		t.Fatal(err)
	}
	p, status := planInProgress(t, st, "T-1", "T-3")
	if !slices.Equal(p.Order, []string{"T-1"}) || len(p.LeftOut) != 1 || !strings.Contains(p.LeftOut[0].Reason, "In Progress") || status != "In Progress" {
		t.Errorf("planned %v, left out %+v, T-3 in %q; want T-3 left out and left in progress", p.Order, p.LeftOut, status)
	}
}

// planInProgress plans keys from pickedTracker, whose T-3 is in progress,
// and returns the plan and T-3's status after it.
func planInProgress(t *testing.T, st *store.Store, keys ...string) (plan.Plan, string) {
	t.Helper()
	ctx := context.Background()
	o := planOpts(t, t.TempDir())
	o.Team, o.Tickets, o.InProgressState = "T", keys, "In Progress"
	tr := pickedTracker(t)
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes")}}
	_, p, err := makePlan(ctx, st, o, planNames{}, tr, rt, io.Discard)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	tk, err := tr.Get(ctx, "T-3")
	if err != nil {
		t.Fatal(err)
	}
	return p, tk.Status
}
