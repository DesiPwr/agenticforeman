package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// plannedRun records a planned run of epic in o/r with a plan of tickets,
// and returns it.
func plannedRun(t *testing.T, st *store.Store, epic string, tickets ...plan.Ticket) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: epic, StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(plan.Derive(nil, tickets, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	return r
}

// The inbox lists, in order, the plans waiting for approval in any run,
// the pull requests ready to merge (prwait_test.go has those blocked on
// review), the held and stalled tickets with why
// and where their work is kept, and the questions and messages to the
// operator, each with the run and ticket its page is found by.
func TestBackendInboxListsEachKindOfItem(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-32", State: scheduler.StateHeld},
		{RunID: f.run.ID, Key: "DEV-33", State: scheduler.StateStalled, Branch: "afm/dev-33", PR: 12},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	for _, ev := range []store.Event{
		stallEv(t, "DEV-33", scheduler.EventStalled, map[string]any{"reason": "no report twice", "ref": "refs/afm/recovery/DEV-33/9", "kept": "/wt/dev-33"}),
		stallEv(t, "DEV-32", scheduler.EventStallHeld, map[string]any{"decision": "needs a person to pick the schema"}),
	} {
		ev.RunID = f.run.ID
		if _, err := f.st.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int64
	for _, m := range []store.Message{
		{RunID: f.run.ID, From: "builder-DEV-29", To: operator, Kind: store.KindQuestion, Body: "which db?"},
		{RunID: f.run.ID, From: "architect", To: operator, Kind: store.KindInfo, Body: "plan changed"},
	} {
		sent, err := f.st.SendMessage(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sent.ID)
	}
	// Of two waiting plans for one epic, afm run builds only the newer; an
	// approved plan waits for nobody.
	plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	next := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"}, plan.Ticket{Key: "DEV-51"})
	done := plannedRun(t, f.st, "Done", plan.Ticket{Key: "DEV-60"})
	if err := f.st.ApprovePlan(ctx, done.ID, "n"); err != nil {
		t.Fatal(err)
	}

	// #8 is approved, green and clean, so ready to merge; #10 waits on
	// GitHub working out whether it merges, which needs no person.
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "sha8", URL: "u8", MergeState: "clean"}

	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	items = withoutSince(t, items)
	want := []api.InboxItem{
		{Kind: "plan", Subject: "Next", RunID: next.ID, Text: "the plan for run 4 (Next, 2 tickets) waits for approval"},
		{Kind: "merge", Subject: "DEV-28", RunID: f.run.ID, Ticket: "DEV-28", PR: 8, URL: "u8", Reason: "ready to merge",
			Text: "pull request #8 is ready to merge: afm merge DEV-28"},
		{ID: heldID(f.run.ID, "DEV-32"), Kind: "held", Subject: "DEV-32", RunID: f.run.ID, Ticket: "DEV-32", Reason: "needs a person to pick the schema",
			Text: "held: needs a person to pick the schema"},
		{ID: heldID(f.run.ID, "DEV-33"), Kind: "stalled", Subject: "DEV-33", RunID: f.run.ID, Ticket: "DEV-33", PR: 12, Reason: "no report twice",
			Ref: "refs/afm/recovery/DEV-33/9", Kept: "/wt/dev-33", Text: "stalled: no report twice; its work is in refs/afm/recovery/DEV-33/9"},
		{Kind: "question", Subject: "builder-DEV-29", RunID: f.run.ID, Ticket: "DEV-29", Message: ids[0], Text: "which db?"},
		{Kind: "message", Subject: "architect", RunID: f.run.ID, Message: ids[1], Text: "plan changed"},
	}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("inbox =\n%+v\nwant\n%+v", items, want)
	}
}

// withoutSince checks each merge item says since when it waits, then
// clears that time so the items compare whole.
func withoutSince(t *testing.T, items []api.InboxItem) []api.InboxItem {
	t.Helper()
	for i := range items {
		if items[i].Kind != "merge" {
			continue
		}
		if items[i].Since == nil {
			t.Errorf("merge item %+v says no since", items[i])
		}
		items[i].Since = nil
	}
	return items
}

func TestBackendRunPlanLaysOutThePlan(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := plannedRun(t, f.st, "Next",
		plan.Ticket{Key: "DEV-50", Title: "API", Produces: []string{"api"}, Size: "S"},
		plan.Ticket{Key: "DEV-51", Title: "UI", Consumes: []string{"api"}, BuildsOn: []string{"DEV-50"}},
		plan.Ticket{Key: "DEV-52", Title: "CLI", Produces: []string{"api"}})
	if _, err := f.st.RecordDecision(ctx, store.Decision{RunID: r.ID, Question: "surface:api", Answer: "DEV-50 owns it",
		Reason: "it lands first", Tickets: []string{"DEV-50"}}); err != nil {
		t.Fatal(err)
	}
	v, err := f.b.RunPlan(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if v.Run.ID != r.ID || v.State != api.PlanWaiting || v.CreatedAt.IsZero() {
		t.Errorf("plan = run %d state %q created %v", v.Run.ID, v.State, v.CreatedAt)
	}
	byKey := checkBuildOrder(t, f.st, r.ID, v.Tickets)
	if a := byKey["DEV-50"]; a.Title != "API" || a.Size != "S" || !slices.Equal(a.Produces, []string{"api"}) || a.Role == "" {
		t.Errorf("producer = %+v", a)
	}
	if ui := byKey["DEV-51"]; !slices.Equal(ui.Consumes, []string{"api"}) || ui.Ready || !slices.Equal(ui.WaitsForContracts, []string{"api"}) {
		t.Errorf("consumer = %+v", ui)
	}
	if ui := byKey["DEV-51"]; !slices.Equal(ui.BuildsOn, []string{"DEV-50"}) || !slices.Equal(ui.WaitsForTickets, []string{"DEV-50"}) {
		t.Errorf("DEV-51 builds on %v, waits for %v; want DEV-50 for both", ui.BuildsOn, ui.WaitsForTickets)
	}
	if len(v.ConflictSets) != 1 || v.ConflictSets[0].Surface != "api" || len(v.ConflictSets[0].Tickets) != 2 {
		t.Errorf("conflict sets = %+v", v.ConflictSets)
	}
	if len(v.Decisions) != 1 || v.Decisions[0].Answer != "DEV-50 owns it" || v.Decisions[0].Reason != "it lands first" {
		t.Errorf("decisions = %+v", v.Decisions)
	}
	if _, err := f.b.RunPlan(ctx, 99); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("RunPlan(99) err = %v, want not found", err)
	}
}

// The plan page is given the pairs of tickets that write contracts for
// each other, so a person can split them before approving.
func TestBackendRunPlanFlagsContractCycles(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := plannedRun(t, f.st, "Next",
		plan.Ticket{Key: "DEV-50", Produces: []string{"statement"}, Consumes: []string{"chargeback"}},
		plan.Ticket{Key: "DEV-51", Produces: []string{"chargeback"}, Consumes: []string{"statement"}})
	v, err := f.b.RunPlan(context.Background(), api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.ContractCycles) != 1 || !strings.HasPrefix(v.ContractCycles[0], "DEV-50 and DEV-51 write contracts for each other") {
		t.Errorf("contract cycles = %q, want DEV-50 and DEV-51 flagged", v.ContractCycles)
	}
	r = plannedRun(t, f.st, "Other", plan.Ticket{Key: "DEV-60", Produces: []string{"api"}}, plan.Ticket{Key: "DEV-61", Consumes: []string{"api"}})
	if v, err = f.b.RunPlan(context.Background(), api.RunRef(r.ID)); err != nil || len(v.ContractCycles) != 0 {
		t.Errorf("a producer and its consumer: contract cycles = %q (err %v), want none", v.ContractCycles, err)
	}
}

// checkBuildOrder wants tickets in the saved plan's build order, and
// returns them by key.
// Each ticket of the plan page says what it waits for in plain words: which
// ticket, which surface, and whether a contract, a blocker or a conflict set.
func TestBackendRunPlanSaysEachWaitInPlainWords(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := plannedRun(t, f.st, "Next",
		plan.Ticket{Key: "DEV-50", Title: "API", Produces: []string{"api"}},
		plan.Ticket{Key: "DEV-51", Title: "UI", Consumes: []string{"api"}, BuildsOn: []string{"DEV-50"}},
		plan.Ticket{Key: "DEV-52", Title: "CLI", Produces: []string{"api"}})
	v, err := f.b.RunPlan(context.Background(), api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string][]string{}
	for _, pt := range v.Tickets {
		byKey[pt.Key] = pt.Waits
	}
	for key, want := range map[string][]string{
		"DEV-50": {"Never builds at the same time as DEV-52: DEV-50 and DEV-52 both change the design of api, and each relies on it as the other leaves it, so they never build at once (a conflict set)"},
		"DEV-51": {"Waits for the api contract, which DEV-50 or DEV-52 writes (a contract)",
			"Waits for DEV-50 to merge: it builds on DEV-50's code (a blocker)"},
	} {
		if !slices.Equal(byKey[key], want) {
			t.Errorf("%s waits %q, want %q", key, byKey[key], want)
		}
	}
}

func checkBuildOrder(t *testing.T, st *store.Store, runID int64, tickets []api.PlanTicket) map[string]api.PlanTicket {
	t.Helper()
	saved, err := st.GetPlan(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]api.PlanTicket{}
	var order []string
	for _, tk := range tickets {
		order = append(order, tk.Key)
		byKey[tk.Key] = tk
	}
	if !slices.Equal(order, p.Order) || len(order) != len(p.Tickets) {
		t.Errorf("build order = %v, want the plan's %v", order, p.Order)
	}
	return byKey
}

func TestBackendApprovesAWaitingPlan(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	v, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if v.State != api.PlanApproved || v.ApprovedBy != "ann" || v.ApprovedAt == nil {
		t.Errorf("approved plan = %+v", v)
	}
	if len(v.Timeline) != 1 || v.Timeline[0].Text != "approved by ann" {
		t.Errorf("approved plan's timeline = %+v", v.Timeline)
	}
	saved, err := f.st.GetPlan(ctx, r.ID)
	if err != nil || saved.ApprovedBy != "ann" {
		t.Errorf("saved plan = %+v, %v", saved, err)
	}
	if evs, _ := f.st.ListSubjectEvents(ctx, r.ID, planSubject, EventPlanApproved); len(evs) != 1 {
		t.Errorf("approval events = %+v", evs)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "bob"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving again: err = %v, want conflict", err)
	}
	if _, err := f.b.RejectPlan(ctx, api.RunRef(r.ID), "bob", ""); !errors.Is(err, api.ErrConflict) {
		t.Errorf("rejecting an approved plan: err = %v, want conflict", err)
	}
}

// A rejected plan's run stops, so afm run never builds it, and the plan
// says who rejected it and why.
func TestBackendRejectsAWaitingPlan(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	v, err := f.b.RejectPlan(ctx, api.RunRef(r.ID), "ann", "split DEV-50 first")
	if err != nil {
		t.Fatal(err)
	}
	if v.State != api.PlanRejected || v.RejectedBy != "ann" || v.RejectReason != "split DEV-50 first" || v.Run.State != store.RunStopped {
		t.Errorf("rejected plan = %+v", v)
	}
	if len(v.Timeline) != 1 || v.Timeline[0].Kind != EventPlanRejected || v.Timeline[0].Text != "rejected by ann: split DEV-50 first" {
		t.Errorf("rejected plan's timeline = %+v", v.Timeline)
	}
	if _, err := f.st.LatestPlannedRun(ctx, "Next", "o/r"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a rejected plan is still planned: %v", err)
	}
	if again, err := f.b.RunPlan(ctx, api.RunRef(r.ID)); err != nil || again.State != api.PlanRejected || again.RejectReason != "split DEV-50 first" {
		t.Errorf("read back = %+v, %v", again, err)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "bob"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving a rejected plan: err = %v, want conflict", err)
	}
}

// Only the newest waiting plan of an epic is built, so an older one cannot
// be approved, and says it was superseded. A running run's plan waits for no
// one either.
func TestBackendRefusesAPlanThatWaitsNoMore(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	old := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"})
	if v, err := f.b.RunPlan(ctx, api.RunRef(old.ID)); err != nil || v.State != api.PlanSuperseded {
		t.Errorf("older plan = %q, %v; want superseded", v.State, err)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(old.ID), "ann"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving a superseded plan: err = %v, want conflict", err)
	}
	if _, err := f.b.ApprovePlan(ctx, api.RunRef(f.run.ID), "ann"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approving a running run's plan: err = %v, want conflict", err)
	}
}
