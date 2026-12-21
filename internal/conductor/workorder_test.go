package conductor

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// a machine is handed the ticket with the approved plan: the
// grant's plan part carries the checks it must pass and, from the
// scheduler's work order, the surfaces it produces and consumes and their
// paths; its brief is the order's, contracts and commit shape included;
// and the run's stack goes with it. A review placed elsewhere is handed
// the same.
func TestAGrantCarriesTheTicketsPartOfTheApprovedPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	stack := &workerproto.StackSpec{Files: []string{"compose.yml"}, TestCommand: "go test -run {test} {package}", Checks: []string{"make itest"}}
	f.rw.run.CommitShape, f.rw.run.Stack = "type(scope): KEY summary", stack
	o := scheduler.WorkOrder{Produces: []string{"api"}, Consumes: []string{"db"}, Surfaces: []string{"api/", "db/"}}
	go func() { _, _ = f.rw.BuildOrdered(context.Background(), "ann", ticket, o) }()

	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	want := workerproto.PlanPart{Repo: "acme/web", Base: "main", Branch: "afm/dev-7", Checks: []string{"make test"},
		Produces: []string{"api"}, Consumes: []string{"db"}, Surfaces: []string{"api/", "db/"}}
	if !reflect.DeepEqual(g.Plan, want) {
		t.Errorf("plan = %+v; want %+v", g.Plan, want)
	}
	if wantBrief := o.Brief("DEV-7", "afm/dev-7", "type(scope): KEY summary"); g.Brief != wantBrief {
		t.Errorf("brief = %q; want the work order's", g.Brief)
	}
	if g.Stack == nil || !slices.Equal(g.Stack.Files, stack.Files) || !slices.Equal(g.Stack.Checks, stack.Checks) {
		t.Errorf("stack = %+v; want the run's", g.Stack)
	}
}

// Build with no work order still names the run's checks in the plan part.
func TestAGrantWithNoWorkOrderNamesTheRunsChecks(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	_ = f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if !slices.Equal(g.Plan.Checks, []string{"make test"}) || g.Brief != "Build DEV-7." || g.Stack != nil {
		t.Errorf("grant plan %+v, brief %q, stack %+v; want the run's checks, its brief and no stack", g.Plan, g.Brief, g.Stack)
	}
}
