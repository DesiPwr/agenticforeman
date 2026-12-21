package app

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// afm run --continue <run> --ticket <KEY> records the ticket as added by
// hand, once, for the run to place in its plan; a run whose plan is not
// approved yet is refused.
func TestAddingATicketByHandRecordsItForTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	b := &backend{st: st}
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := b.AddRunTickets(ctx, api.RunRef(r.ID), api.AddTicketsOptions{Tickets: []string{"OPS-7"}, By: "naresh"})
		if err != nil || got.ID != r.ID || got.State != store.RunRunning {
			t.Fatalf("AddRunTickets = %+v, %v", got, err)
		}
	}
	evs, err := st.ListKindEvents(ctx, r.ID, scheduler.EventTicketAdded)
	if err != nil || len(evs) != 1 || evs[0].Subject != "OPS-7" || evs[0].Body != "naresh" {
		t.Errorf("added events = %+v, %v; want OPS-7 once, by naresh", evs, err)
	}
	planned, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddRunTickets(ctx, api.RunRef(planned.ID), api.AddTicketsOptions{Tickets: []string{"OPS-7"}}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("adding to a planned run: err = %v, want a conflict", err)
	}
}

// A ticket added to a run that ended and cannot be continued is refused
// with why, and not recorded, so it is never silently lost; one
// added to a stopped run is recorded for its continue to take in.
func TestAddingATicketToAnEndedRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	b := &backend{st: st}
	finished, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunFinished, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.AddRunTickets(ctx, api.RunRef(finished.ID), api.AddTicketsOptions{Tickets: []string{"OPS-7"}, By: "naresh"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "cannot be continued") || !strings.Contains(err.Error(), "OPS-7") {
		t.Errorf("adding to a finished run: err = %v, want a conflict saying OPS-7 cannot join as the run cannot be continued", err)
	}
	if evs, _ := st.ListKindEvents(ctx, finished.ID, scheduler.EventTicketAdded); len(evs) != 0 {
		t.Errorf("added events = %+v, want none for a refused add", evs)
	}
	stopped, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddRunTickets(ctx, api.RunRef(stopped.ID), api.AddTicketsOptions{Tickets: []string{"OPS-7"}, By: "naresh"}); err != nil {
		t.Fatalf("adding to a stopped run: %v", err)
	}
	if evs, _ := st.ListKindEvents(ctx, stopped.ID, scheduler.EventTicketAdded); len(evs) != 1 {
		t.Errorf("added events = %+v, want OPS-7 recorded for the continue", evs)
	}
}

// Naming a ticket parked by a decision, or held with afm
// hold, records it as added again, even when it was added by hand before,
// so the run brings it back.
func TestNamingAParkedTicketRecordsItAgain(t *testing.T) {
	t.Parallel()
	for name, waits := range map[string]func(runID int64) string{
		"parked by a decision": func(runID int64) string { return scheduler.ParkedWaits(45, runID, "XY-4083") },
		"held with afm hold":   func(int64) string { return scheduler.OperatorHeldWaits("naresh", "wrong approach") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			st, _ := openAppStore(t)
			b := &backend{st: st}
			r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunStopped, Repo: "o/r"})
			if err != nil {
				t.Fatal(err)
			}
			add := func() {
				t.Helper()
				if _, err := b.AddRunTickets(ctx, api.RunRef(r.ID), api.AddTicketsOptions{Tickets: []string{"XY-4083"}, By: "naresh"}); err != nil {
					t.Fatal(err)
				}
			}
			add()
			if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-4083", State: scheduler.StateHeld, Waits: waits(r.ID)}); err != nil {
				t.Fatal(err)
			}
			add()
			evs, err := st.ListKindEvents(ctx, r.ID, scheduler.EventTicketAdded)
			if err != nil || len(evs) != 2 {
				t.Errorf("added events = %+v, %v; want XY-4083 added again once out", evs, err)
			}
		})
	}
}

// A run planned from an epic's whole set of
// tickets as picked keys takes the epic, as one planned from the epic does;
// one of only some of them takes only those.
func TestAPlanTakesItsEpicOnlyWhenItHoldsTheWholeSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		picked []string
		takes  bool
	}{
		{"the epic's ready tickets", nil, true},
		{"every ready ticket of the epic, picked", []string{"T-1", "T-4"}, true},
		{"some of the epic's tickets, picked", []string{"T-1"}, false},
		{"the epic's tickets and another epic's, picked", []string{"T-1", "T-2", "T-4"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			st, _ := openAppStore(t)
			o := planOpts(t, t.TempDir())
			o.Team, o.Tickets = "T", tc.picked
			rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes"), relReply("consumes")}}
			_, p, err := makePlan(ctx, st, o, planNames{}, pickedTracker(t), rt, &bytes.Buffer{})
			if err != nil {
				t.Fatalf("makePlan: %v", err)
			}
			if p.TakesEpic != tc.takes {
				t.Errorf("takes epic = %v, want %v (planned %v)", p.TakesEpic, tc.takes, p.Order)
			}
		})
	}
}

// A run taking its epic lists the whole epic, so it sees tickets filed
// after planning; one of named tickets lists only those.
func TestARunTakingItsEpicListsTheWholeEpic(t *testing.T) {
	t.Parallel()
	o := cli.RunOptions{Team: "T", Project: "Billing", ReadyState: "Todo"}
	if q := runQuery(o, plan.Plan{Picked: []string{"T-1", "T-4"}, TakesEpic: true}); q.Keyed() || q.Project != "Billing" {
		t.Errorf("query of a whole epic = %+v, want the project, unkeyed", q)
	}
	if q := runQuery(o, plan.Plan{Picked: []string{"T-1"}}); !slices.Equal(q.Keys, []string{"T-1"}) {
		t.Errorf("query of named tickets = %+v, want exactly T-1", q)
	}
	if runEpic("Billing", plan.Plan{}) != "Billing" || runEpic("Billing", plan.Plan{Picked: []string{"T-1"}}) != "" {
		t.Error("an epic's plan must take the epic and a plan of named tickets must not")
	}
}

// afm status says which tickets the run takes.
func TestStatusSaysWhichTicketsTheRunTakes(t *testing.T) {
	t.Parallel()
	r := store.Run{ID: 19, Epic: "XY-3508"}
	if got := scopeText(r, plan.Plan{Picked: []string{"XY-1", "XY-2"}}, false); !strings.Contains(got, "takes only its named tickets: XY-1, XY-2") ||
		!strings.Contains(got, "afm run --continue 19 --ticket") {
		t.Errorf("named tickets' scope = %q", got)
	}
	if got := scopeText(r, plan.Plan{Picked: []string{"XY-1", "XY-2"}}, true); strings.Contains(got, "--continue") {
		t.Errorf("scope of a run that cannot be continued = %q; want no afm run --continue offered", got)
	}
	if got := scopeText(r, plan.Plan{Picked: []string{"XY-1"}, TakesEpic: true}, false); !strings.Contains(got, "filed under XY-3508 after planning join it") {
		t.Errorf("epic's scope = %q", got)
	}
}

// The live joiner places a joining ticket in the run's plan, keeping the
// plan approved, and refuses one the plan left out at planning.
func TestTheRunJoinerKeepsThePlanApproved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	approved := plan.Derive(nil, []plan.Ticket{{Key: "T-1"}}, nil)
	approved.TakesEpic, approved.LeftOut = true, []plan.HeldTicket{{Key: "T-3", Reason: "in progress"}}
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, approved)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	rt := &scriptedRunner{replies: []string{`{"choices": {"size": "S"}, "builds_on": [], "reason": "r"}`}}
	arch, err := plan.NewArchitect(rt, st, plan.ArchitectConfig{RunID: r.ID, Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	j, err := newRunJoiner(arch, st, r, cli.RunOptions{Repo: repo, GitHubRepo: "o/r"}, planNames{}, approved)
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Join(ctx, tracker.Ticket{Key: "T-5", Title: "Late", Description: pickedCriteria}, []string{"T-1"}, []string{"T-1"})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if !got.Plan.Planned("T-5") || !slices.Equal(got.Plan.WaitsFor("T-5"), []string{"T-1"}) {
		t.Errorf("joined plan does not plan T-5 after T-1: %v", got.Plan.WaitsFor("T-5"))
	}
	if p, ok := got.Plan.(plan.Plan); !ok || !p.OpenWhenJoined("T-1", "T-5") {
		t.Error("the joined plan does not record T-1's pull request open as T-5 joined")
	}
	sp, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sp.Approved() || !strings.Contains(sp.Body, `"T-5"`) {
		t.Errorf("saved plan approved %v, holds T-5 %v; want both", sp.Approved(), strings.Contains(sp.Body, `"T-5"`))
	}
	if _, err := j.Join(ctx, tracker.Ticket{Key: "T-3"}, nil, nil); err == nil {
		t.Error("a ticket the plan left out joined")
	}
}

// A blocker the run dropped from its saved plan, its tracker link
// removed, stays dropped when a later ticket joins: the joiner places it
// in the saved plan, not the copy it was made with.
func TestAJoinKeepsABlockerTheRunDropped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	approved := plan.Derive(nil, []plan.Ticket{{Key: "T-1"}, {Key: "T-2", DependsOn: []string{"T-1"}}}, nil)
	approved.TakesEpic = true
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, approved)); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	dropped, ok := approved.WithoutBlocker("T-2", "T-1")
	if !ok {
		t.Fatal("WithoutBlocker refused T-2's link to T-1")
	}
	if err := st.BlockerUnlinked(ctx, r.ID, mustJSON(t, dropped), "T-2", "T-1"); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	rt := &scriptedRunner{replies: []string{`{"choices": {"size": "S"}, "builds_on": [], "reason": "r"}`}}
	arch, err := plan.NewArchitect(rt, st, plan.ArchitectConfig{RunID: r.ID, Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	j, err := newRunJoiner(arch, st, r, cli.RunOptions{Repo: repo, GitHubRepo: "o/r"}, planNames{}, approved)
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Join(ctx, tracker.Ticket{Key: "T-5", Title: "Late", Description: pickedCriteria}, nil, nil)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if !got.Plan.Planned("T-5") || len(got.Plan.WaitsFor("T-2")) != 0 {
		t.Errorf("joined plan: T-5 planned %v, T-2 waits for %q; want T-5 in and T-2 waiting for nothing", got.Plan.Planned("T-5"), got.Plan.WaitsFor("T-2"))
	}
	sp, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := plan.Load(sp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := saved.Ticket("T-2"); len(e.DependsOn) != 0 || !saved.Planned("T-5") {
		t.Errorf("saved plan: T-2 depends on %q, T-5 planned %v; want nothing and T-5 in", e.DependsOn, saved.Planned("T-5"))
	}
}
