package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// shopRunOf is a run of the shop epic in state, SHOP-1 merged in it and
// SHOP-2 held, its options kept when kept is true, as afm run keeps them
// now; an older afm kept none.
func shopRunOf(t *testing.T, f *buildFixture, state string, kept bool) store.Run {
	t.Helper()
	ctx := context.Background()
	st := f.b.st
	if err := st.SetEpicBuild(ctx, store.EpicBuild{Epic: shopEpic, Project: "shop", Builders: 3, UsageMax: 0.9, WeeklyCap: 0.95}); err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: state, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "SHOP-1"}, {Key: "SHOP-2"}}, nil)
	p.Picked = []string{"SHOP-1", "SHOP-2"}
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "ann"); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{{RunID: r.ID, Key: "SHOP-1", State: scheduler.StateDone},
		{RunID: r.ID, Key: "SHOP-2", State: scheduler.StateHeld}} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if kept {
		if err := st.SetRunStart(ctx, r.ID, `{"Project":"`+shopEpic+`","GitHubRepo":"acme/shop"}`); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// A stopped run that cannot be continued holds none of its tickets: those
// not done are offered to build again, saying why, and building plans them
// in a new run. A stopped run that can be continued, and a running one,
// still hold theirs.
func TestAStoppedRunThatCannotBeContinuedFreesItsTickets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		state string
		kept  bool
		want  []string
	}{
		{"stopped, options not kept", store.RunStopped, false, []string{"SHOP-2"}},
		{"stopped, options kept", store.RunStopped, true, nil},
		{"running", store.RunRunning, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBuildFixture(t)
			f.approveAll(t)
			r := shopRunOf(t, f, tc.state, tc.kept)
			e := f.epic(t)
			if !slices.Equal(e.ToBuild, tc.want) || e.CanBuild != (tc.want != nil) {
				t.Fatalf("to build %q, can build %v; want %q", e.ToBuild, e.CanBuild, tc.want)
			}
			if tc.want == nil && e.OfferedAgain != "" {
				t.Errorf("offered again %q; want nothing offered again", e.OfferedAgain)
			}
			if tc.want != nil {
				checkFreed(t, f, r, e)
			}
		})
	}
}

// checkFreed checks the epic e says why stopped run r's tickets are offered
// again, as afm status does, and that building plans them in a new run.
func checkFreed(t *testing.T, f *buildFixture, r store.Run, e api.Epic) {
	t.Helper()
	if e.Stage != api.EpicReadyToBuild || !strings.Contains(e.OfferedAgain, "cannot be continued") {
		t.Errorf("stage %q, offered again %q; want ready to build, saying the run cannot be continued", e.Stage, e.OfferedAgain)
	}
	if !strings.Contains(e.Activity.Now.Text, "cannot be continued") {
		t.Errorf("Now = %q; want it to say the run cannot be continued", e.Activity.Now.Text)
	}
	st, err := f.b.RunStatus(context.Background(), api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if st.Run.Continuable || !strings.Contains(st.Text, "cannot be continued") || strings.Contains(st.Text, "--continue") {
		t.Errorf("afm status: continuable %v, text\n%s\nwant it to say the run cannot be continued and its tickets are offered again",
			st.Run.Continuable, st.Text)
	}
	f.build(t, api.EpicBuildOptions{})
	plans, _ := f.recorded()
	if len(plans) != 1 || !slices.Equal(plans[0].Tickets, []string{"SHOP-2"}) {
		t.Errorf("plans = %+v; want one new plan of SHOP-2", plans)
	}
}

// A ticket held in a stopped run waits on no person: Home, the epic's page
// and the inbox do not ask for it, and Now/Next say the run is stopped and
// what to do next.
func TestAStoppedRunsHeldTicketsAreNotNeedsMe(t *testing.T) {
	t.Parallel()
	for _, kept := range []bool{false, true} {
		t.Run(map[bool]string{false: "cannot be continued", true: "can be continued"}[kept], func(t *testing.T) {
			t.Parallel()
			f := newBuildFixture(t)
			f.approveAll(t)
			r := shopRunOf(t, f, store.RunStopped, kept)
			e := f.epic(t)
			noHeldNeed(t, "epic page", e.NeedsMe)
			checkStoppedLines(t, e.Activity, kept)
			h, err := f.b.Home(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, he := range h.Epics {
				noHeldNeed(t, "Home", he.NeedsMe)
			}
			items, err := f.b.Inbox(context.Background(), api.RunRef(r.ID))
			if err != nil {
				t.Fatal(err)
			}
			if i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == "held" }); i >= 0 {
				t.Errorf("inbox item %+v; want no held ticket of a stopped run", items[i])
			}
		})
	}
}

func noHeldNeed(t *testing.T, where string, n api.NeedsMe) {
	t.Helper()
	if i := slices.IndexFunc(n.Items, func(it api.NeedItem) bool { return it.Kind == api.NeedHeld }); i >= 0 {
		t.Errorf("%s needs me %+v; want no held ticket of a stopped run", where, n.Items[i])
	}
}

// checkStoppedLines checks Now/Next ask nothing for a held ticket, and say
// the run is stopped and the next step: continue it when it can be (kept),
// else build the epic again.
func checkStoppedLines(t *testing.T, a api.Activity, kept bool) {
	t.Helper()
	both := a.Now.Text + " / " + a.Next.Text
	if strings.Contains(both, "Held") || strings.Contains(both, "wait on you") {
		t.Errorf("Now/Next %q asks for a held ticket of a stopped run", both)
	}
	next := "build the epic again"
	if kept {
		next = "afm run --continue"
	}
	if !strings.Contains(a.Now.Text, "stopped") || !strings.Contains(both, next) {
		t.Errorf("Now/Next = %q; want the run stopped and the next step: %s", both, next)
	}
}
