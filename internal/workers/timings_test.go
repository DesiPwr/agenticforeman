package workers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// steps keeps a finished build of ticket on machine, each step a sixth of
// total, ending now.
func (f fixture) steps(t *testing.T, run int64, ticket, machine string, total time.Duration) {
	t.Helper()
	each := total / time.Duration(len(store.TicketStepNames))
	at := f.clock.t.Add(-total)
	for i, step := range store.TicketStepNames {
		outcome := store.StepNext
		if i == len(store.TicketStepNames)-1 {
			outcome = store.StepDone
		}
		if _, err := f.st.AddTicketStep(context.Background(), store.TicketStep{RunID: run, Ticket: ticket, Machine: machine, Step: step,
			StartedAt: at, EndedAt: at.Add(each), Outcome: outcome}); err != nil {
			t.Fatal(err)
		}
		at = at.Add(each)
	}
}

// The timings give each ticket's steps and total on the machine that
// built it, and a machine's speed per repo against the conductor's
// .
func TestTimingsCompareAMachineWithTheConductor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	_, run := f.machine(t, "box", store.MachineOnline)
	f.steps(t, run, "DEV-1", "box", 12*time.Minute)
	f.steps(t, run, "DEV-2", "box", 18*time.Minute)
	f.steps(t, run, "DEV-3", "conductor", 30*time.Minute)
	// A build still running counts in the list, not in the speed.
	if _, err := f.st.AddTicketStep(ctx, store.TicketStep{RunID: run, Ticket: "DEV-4", Machine: "box", Step: store.StepBuild, StartedAt: f.clock.t.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}

	box, err := f.svc.WorkerTimings(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	if len(box.Tickets) != 3 {
		t.Fatalf("box's tickets = %+v; want three", box.Tickets)
	}
	byKey := map[string]api.TicketTiming{}
	for _, tt := range box.Tickets {
		byKey[tt.Ticket] = tt
	}
	dev1 := byKey["DEV-1"]
	if !dev1.Done || dev1.Seconds != 720 || len(dev1.Steps) != 6 || dev1.Steps[2].Step != store.StepBuild || dev1.Steps[2].Seconds != 120 {
		t.Errorf("DEV-1 = %+v; want six steps of two minutes, done in 720 s", dev1)
	}
	if open := byKey["DEV-4"]; open.Done || open.Steps[0].EndedAt != nil || open.Seconds != 60 {
		t.Errorf("the running build = %+v; want it open, a minute so far", open)
	}
	if len(box.Speed) != 1 {
		t.Fatalf("speed = %+v; want acme/a", box.Speed)
	}
	sp := box.Speed[0]
	if sp.Repo != "acme/a" || sp.Tickets != 2 || sp.Minutes != 15 || sp.ConductorTickets != 1 || sp.ConductorMinutes != 30 || !strings.Contains(sp.Says, "2.0x as fast") {
		t.Errorf("speed = %+v; want 15 min against the conductor's 30, 2.0x as fast", sp)
	}

	all, err := f.svc.WorkerTimings(ctx, "")
	if err != nil || len(all.Tickets) != 4 {
		t.Errorf("every timing = %+v, %v; want four tickets", all, err)
	}
	cond, err := f.svc.WorkerTimings(ctx, "conductor")
	if err != nil || len(cond.Tickets) != 1 || len(cond.Speed) != 0 {
		t.Errorf("the conductor's timings = %+v, %v; want DEV-3 and no speed against itself", cond, err)
	}
}

// With no conductor build of a repo, the speed says there is nothing to
// compare with yet; a retried ticket counts its latest build only.
func TestTimingsWithNothingToCompare(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	_, run := f.machine(t, "box", store.MachineOnline)
	if _, err := f.st.AddTicketStep(ctx, store.TicketStep{RunID: run, Ticket: "DEV-1", Machine: "box", Step: store.StepStart,
		StartedAt: f.clock.t.Add(-2 * time.Hour), EndedAt: f.clock.t.Add(-time.Hour), Outcome: store.StepStopped}); err != nil {
		t.Fatal(err)
	}
	f.steps(t, run, "DEV-1", "box", 6*time.Minute)
	got, err := f.svc.WorkerTimings(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tickets) != 1 || got.Tickets[0].Seconds != 360 {
		t.Errorf("tickets = %+v; want the latest build alone, 360 s", got.Tickets)
	}
	if len(got.Speed) != 1 || !strings.Contains(got.Speed[0].Says, "no ticket of acme/a built on the conductor") {
		t.Errorf("speed = %+v", got.Speed)
	}
}
