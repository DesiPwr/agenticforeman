package e2eseed

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The worker scenario: an approved, online worker machine the e2e
// harness's worker process reports as, and a ticket placed with its
// reason, until the parts that join workers and build on them (DEV-403 to
// DEV-405) let a flow make both for real.
const (
	WorkerMachine = "e2e-worker"
	WorkerSlots   = 2
	PlacedTicket  = "DEV-1"
	PlacedWhy     = "its repo is already cloned"
)

func (s seeder) worker(ctx context.Context) error {
	if _, err := s.st.CreateMachine(ctx, store.Machine{Name: WorkerMachine, Owner: "e2e", State: store.MachineOnline,
		SlotsOffered: WorkerSlots, SlotsAllowed: WorkerSlots}); err != nil {
		return fmt.Errorf("keep the worker: %w", err)
	}
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Placed", StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the placed run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: PlacedTicket}); err != nil {
		return err
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: PlacedTicket, Repo: s.repo, State: scheduler.StateBuilding,
		Branch: "afm/dev-1"}); err != nil {
		return fmt.Errorf("save %s: %w", PlacedTicket, err)
	}
	why := fmt.Sprintf("%s builds it: %s, 1 free slots; %s ranked lower", scheduler.Conductor, PlacedWhy, WorkerMachine)
	body, err := json.Marshal(scheduler.Placed{Machine: scheduler.Conductor, Why: why})
	if err != nil {
		return fmt.Errorf("write %s's placement: %w", PlacedTicket, err)
	}
	if _, err := s.st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: scheduler.EventPlaced, Subject: PlacedTicket, Body: string(body)}); err != nil {
		return fmt.Errorf("record %s's placement: %w", PlacedTicket, err)
	}
	return nil
}
