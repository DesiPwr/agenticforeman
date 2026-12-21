package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Seen 4 Dec 2026 on ORBIT: the epic read "building" while the architect
// planned, nothing approved or started. Now it reads planning until the
// plan is recorded, then plan waiting for approval, naming the run whose
// plan it is; Home says the same.
func TestEpicReadsPlanningThenPlanWaiting(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	ctx := context.Background()
	f.approveAll(t)
	r, err := f.b.st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: store.RunPlanned, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	e := f.epic(t)
	if e.Stage != api.EpicPlanning || e.BuildRun != r.ID || e.PlanState != api.PlanPlanning || e.CanBuild {
		t.Errorf("while planning: stage %q, run %d, plan %q, can build %v; want planning run %d, no button", e.Stage, e.BuildRun, e.PlanState, e.CanBuild, r.ID)
	}
	if c := homeCard(t, home(t, f.b), shopEpic); c.Stage != api.EpicPlanning {
		t.Errorf("Home while planning reads %q, want planning", c.Stage)
	}
	p := plan.Derive(nil, []plan.Ticket{{Key: "SHOP-1"}, {Key: "SHOP-2"}}, nil)
	p.Picked = []string{"SHOP-1", "SHOP-2"}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.b.st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	e = f.epic(t)
	if e.Stage != api.EpicPlanWaiting || e.BuildRun != r.ID || e.PlanState != api.PlanWaiting {
		t.Errorf("plan recorded: stage %q, run %d, plan %q; want plan waiting for approval in run %d", e.Stage, e.BuildRun, e.PlanState, r.ID)
	}
	if c := homeCard(t, home(t, f.b), shopEpic); c.Stage != api.EpicPlanWaiting {
		t.Errorf("Home with the plan waiting reads %q, want plan waiting for approval", c.Stage)
	}
}

// While this server makes an epic's plan, before its run is recorded, the
// epic reads planning too.
func TestEpicReadsPlanningBeforeItsRunIsRecorded(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	f.approveAll(t)
	f.b.epicPlans.begin(shopEpic)
	if e := f.epic(t); e.Stage != api.EpicPlanning {
		t.Errorf("planning, no run yet: stage %q, want planning", e.Stage)
	}
}

// A plan that failed says so on the epic's page, with its error, and the
// epic may be planned again.
func TestEpicSaysItsPlanFailed(t *testing.T) {
	t.Parallel()
	f := newBuildFixture(t)
	ctx := context.Background()
	f.approveAll(t)
	r, err := f.b.st.CreateRun(ctx, store.Run{Epic: shopEpic, StartedBy: "ann", State: store.RunPlanned, Repo: "acme/shop"})
	if err != nil {
		t.Fatal(err)
	}
	if err := planFailed(ctx, f.b.st, r.ID, errTest("architect turn: usage cap")); err != nil {
		t.Fatal(err)
	}
	e := f.epic(t)
	if e.Stage != api.EpicPlanFailed || e.PlanState != api.PlanFailed || e.BuildRun != r.ID || e.BuildError != "architect turn: usage cap" || !e.CanBuild {
		t.Errorf("plan failed: stage %q, plan %q, run %d, error %q, can build %v; want plan failed with its error, may plan again",
			e.Stage, e.PlanState, e.BuildRun, e.BuildError, e.CanBuild)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
