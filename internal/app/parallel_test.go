package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Every plan shows its parallelism before approval, through the API.
func TestThePlanViewShowsItsParallelism(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r := plannedRun(t, f.st, "Next",
		plan.Ticket{Key: "DEV-50", Produces: []string{"api"}},
		plan.Ticket{Key: "DEV-51", Consumes: []string{"api"}},
		plan.Ticket{Key: "DEV-52"})
	v, err := f.b.RunPlan(context.Background(), api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	par := v.Parallelism
	if par == nil || par.Tickets != 3 || !slices.Equal(par.Chain, []string{"DEV-50", "DEV-51"}) || par.Peak != 2 {
		t.Fatalf("parallelism = %+v, want 3 tickets, a chain DEV-50, DEV-51 and a peak of 2", par)
	}
	if par.Builders != scheduler.DefaultPools().Builder.Max {
		t.Errorf("builders = %d, want afm's default cap %d", par.Builders, scheduler.DefaultPools().Builder.Max)
	}
}

// The project said builders 6 and afm plan printed "of 4". A plan made
// with no --builders shows the limit its run will use: the project's, or
// the flag's when one was given.
func TestThePlanShowsTheBuilderLimitItsRunWillUse(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		given int
		want  int
	}{{name: "no flag takes the project's", want: 6}, {name: "a flag wins", given: 5, want: 5}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newBackendFixture(t)
			r := planWithProject(t, f, api.RunOptions{ProjectName: "afm", Builders: tt.given})
			v, err := f.b.RunPlan(ctx, api.RunRef(r.ID))
			if err != nil {
				t.Fatal(err)
			}
			if v.Parallelism == nil || v.Parallelism.Builders != tt.want {
				t.Fatalf("parallelism = %+v, want builders %d", v.Parallelism, tt.want)
			}
			builders, agents, err := f.b.allowedAgents(ctx, r.ID)
			if err != nil || builders != tt.want || agents != 8 {
				t.Errorf("allowed = %d builders, %d agents (%v); want %d and the project's 8", builders, agents, err, tt.want)
			}
		})
	}
}

// planWithProject is a plan of two tickets kept with how its run starts, o,
// and project afm at builders 6 and max_agents 8.
func planWithProject(t *testing.T, f *backendFixture, o api.RunOptions) store.Run {
	t.Helper()
	ctx := context.Background()
	if _, err := f.st.CreateProject(ctx, store.Project{Name: "afm", Options: `{"Builders": 6, "MaxAgents": 8}`}); err != nil {
		t.Fatal(err)
	}
	r := plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"}, plan.Ticket{Key: "DEV-51"})
	body, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetPlanStart(ctx, store.PlanStart{RunID: r.ID, Options: string(body)}); err != nil {
		t.Fatal(err)
	}
	return r
}

// afm plan --show prints the same parallelism.
func TestShowPrintsThePlansParallelism(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, path := openAppStore(t)
	savedPlan(t, st, false)
	var out bytes.Buffer
	if err := Plan(ctx, cli.PlanOptions{Mode: cli.PlanShow, Project: "Billing", GitHubRepo: "o/r", Store: path}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Parallelism: ", "longest chain of holds and blockers", "expected peak of builders running"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show lacks %q:\n%s", want, out.String())
		}
	}
}
