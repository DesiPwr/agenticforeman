package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// oldPlan is a plan as afm saved it before overlaps were classed: XY-1 adds
// to the additive web.routes and defines api, and XY-2 uses both.
func oldPlan(t *testing.T) string {
	t.Helper()
	p := plan.Derive([]plan.Surface{
		{Name: "web.routes", Paths: []string{"web/routes/**"}, Additive: true},
		{Name: "api", Paths: []string{"api/**"}},
	}, []plan.Ticket{
		{Key: "XY-1", Produces: []string{"web.routes", "api"}},
		{Key: "XY-2", Consumes: []string{"web.routes", "api"}},
	}, nil)
	p.Overlaps, p.OverlapsClassed = nil, false
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// A plan approved before overlaps were classed is classed when its run
// continues, recorded with the plan, which stays approved.
func TestPlanApprovedBeforeOverlapsIsClassedWhenItsRunContinues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "ORBIT", StartedBy: "n", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, r.ID, oldPlan(t)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, r.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	_, p, err := runToBuild(ctx, f.st, continueOf(r), "n", mustNotPlan(t))
	if err != nil {
		t.Fatalf("runToBuild: %v", err)
	}
	if !p.Additive("XY-2", "XY-1", "web.routes") || p.Additive("XY-2", "XY-1", "api") {
		t.Errorf("overlaps = %+v, want web.routes additive and api defining", p.Overlaps)
	}
	checkClassedPlanSaved(t, f.st, r.ID)
	st, err := f.b.RunStatus(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"XY-1 and XY-2 on web.routes: additive", "XY-1 and XY-2 on api: defining"} {
		if !strings.Contains(st.Text, want) {
			t.Errorf("status lacks %q:\n%s", want, st.Text)
		}
	}
}

// screenRun is a stopped run whose approved plan is one where XY-1 and
// XY-2 both produce a surface held alone, which the rule leaves unclassed.
// old saves it as an older afm did.
func screenRun(t *testing.T, f *backendFixture, old bool) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "ORBIT", StartedBy: "n", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive([]plan.Surface{{Name: "desk.screen", Paths: []string{"web/desk/**"}, Design: true}}, []plan.Ticket{
		{Key: "XY-1", Title: "Note forms", Produces: []string{"desk.screen"}},
		{Key: "XY-2", Title: "Chargeback form", Produces: []string{"desk.screen"}},
	}, nil)
	if old {
		p.Overlaps, p.OverlapsClassed = nil, false
	}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, r.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	return r
}

// An operator's class is recorded with the plan, still approved, with the
// operator its source, written for a running run to apply, and shown by
// afm status.
func TestAnOperatorClassIsRecordedAndShown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	r := screenRun(t, f, true)
	res, err := f.b.ClassOverlap(ctx, api.RunRef(r.ID), api.OverlapOptions{Tickets: []string{"XY-2", "XY-1"}, Surface: "desk.screen",
		Class: plan.OverlapAdditive, Why: "each only adds a dialog", By: "ana"})
	if err != nil {
		t.Fatalf("ClassOverlap: %v", err)
	}
	if !strings.Contains(res.Text, "XY-1 and XY-2 on desk.screen: additive") {
		t.Errorf("result = %q, want the class", res.Text)
	}
	saved, err := f.st.GetPlan(ctx, r.ID)
	if err != nil || !saved.Approved() {
		t.Fatalf("plan %+v, %v; want it still approved", saved, err)
	}
	kept, err := plan.Load(saved.Body)
	if err != nil || !kept.Additive("XY-1", "XY-2", "desk.screen") || kept.Overlaps[0].Source != plan.OverlapByOperator || kept.Overlaps[0].By != "ana" {
		t.Errorf("saved overlaps = %+v, %v; want additive by the operator ana", kept.Overlaps, err)
	}
	evs, err := f.st.ListKindEvents(ctx, r.ID, store.EventOverlapClassed)
	if err != nil || len(evs) != 1 {
		t.Errorf("events = %+v, %v; want the class written once", evs, err)
	}
	st, err := f.b.RunStatus(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"additive (classed by the operator ana: each only adds a dialog)"} {
		if !strings.Contains(st.Text, want) {
			t.Errorf("status lacks %q:\n%s", want, st.Text)
		}
	}
	if _, err := f.b.ClassOverlap(ctx, api.RunRef(r.ID), api.OverlapOptions{Tickets: []string{"XY-1", "XY-9"}, Surface: "desk.screen",
		Class: plan.OverlapAdditive, Why: "w"}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("a pair the plan lacks = %v, want ErrInvalid", err)
	}
}

// touchPlanner answers each ticket's choice from how, and counts questions.
type touchPlanner struct {
	how   map[string]string
	asked int
}

func (d *touchPlanner) Decide(_ context.Context, q plan.Question) (plan.Answer, error) {
	d.asked++
	got := map[string]string{}
	for _, c := range q.Choices {
		got[c.Name] = d.how[c.Name]
	}
	return plan.Answer{Choices: got, Reason: "each only adds a dialog"}, nil
}

// continuedScreen continues screenRun's old plan as runToBuild does, then
// asks d how its tickets touch the screen, XY-1 having started.
func continuedScreen(t *testing.T, d plan.Decider) (*backendFixture, store.Run, plan.Plan) {
	t.Helper()
	ctx := context.Background()
	f := newBackendFixture(t)
	r := screenRun(t, f, true)
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-1", State: "review"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-2", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	_, p, err := runToBuild(ctx, f.st, continueOf(r), "n", mustNotPlan(t))
	if err != nil {
		t.Fatalf("runToBuild: %v", err)
	}
	return f, r, askOverlaps(ctx, f.st, r.ID, p, d, slog.New(slog.DiscardHandler))
}

// A plan approved by an older afm, continued, has the planner asked how
// its tickets touch the surface they were held apart on, and an additive
// pair from its answers, recorded with the plan.
func TestAnOldPlanWithPlannerAnswersYieldsAnAdditivePairOnContinue(t *testing.T) {
	t.Parallel()
	d := &touchPlanner{how: map[string]string{"XY-1": plan.TouchAddsTo, "XY-2": plan.TouchAddsTo}}
	f, r, p := continuedScreen(t, d)
	if d.asked != 1 || !p.Additive("XY-1", "XY-2", "desk.screen") {
		t.Fatalf("asked %d, overlaps %+v; want one question and the pair additive", d.asked, p.Overlaps)
	}
	saved, err := f.st.GetPlan(context.Background(), r.ID)
	if err != nil || !saved.Approved() {
		t.Fatalf("plan %+v, %v; want it still approved", saved, err)
	}
	kept, err := plan.Load(saved.Body)
	if err != nil || !kept.Additive("XY-1", "XY-2", "desk.screen") || !kept.OverlapsAsked {
		t.Errorf("saved overlaps = %+v (asked %v), %v; want the pair additive, asked", kept.Overlaps, kept.OverlapsAsked, err)
	}
	st, err := f.b.RunStatus(context.Background(), api.RunRef(r.ID))
	if err != nil || !strings.Contains(st.Text, "additive (classed by the planner") {
		t.Errorf("status = %v:\n%s\nwant the planner's class", err, st.Text)
	}
}

// A pair the planner is not sure of builds at once on continue, the second
// to merge brought up to date with the base.
func TestAnUnsurePairBuildsAtOnceOnContinue(t *testing.T) {
	t.Parallel()
	d := &touchPlanner{how: map[string]string{"XY-1": plan.TouchAddsTo, "XY-2": plan.TouchUnsure}}
	_, _, p := continuedScreen(t, d)
	if !p.ReclassedAdditive("XY-1", "XY-2", "desk.screen") {
		t.Errorf("overlaps = %+v, want the pair additive by the planner", p.Overlaps)
	}
	if s, ok := p.Shared("XY-1", "XY-2"); ok {
		t.Errorf("an unsure pair is still kept apart on %s", s)
	}
}

// checkClassedPlanSaved checks run id's saved plan has its overlaps
// recorded, each with a reason, and is still approved.
func checkClassedPlanSaved(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	saved, err := st.GetPlan(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Approved() {
		t.Error("classing the plan's overlaps took its approval away")
	}
	kept, err := plan.Load(saved.Body)
	if err != nil || !kept.OverlapsClassed || len(kept.Overlaps) != 2 {
		t.Errorf("saved plan overlaps = %+v (classed %v), %v; want both recorded", kept.Overlaps, kept.OverlapsClassed, err)
	}
	for _, o := range kept.Overlaps {
		if o.Why == "" {
			t.Errorf("overlap %+v recorded with no reason", o)
		}
	}
}
