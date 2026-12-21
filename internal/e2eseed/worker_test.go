package e2eseed

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// the worker scenario has an approved, online worker for the e2e
// worker process to report as, and a ticket placed with its reason.
func TestTheWorkerScenarioHasAnOnlineWorkerAndAPlacedTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := scenario(t, "worker")
	m, err := st.MachineByName(ctx, WorkerMachine)
	if err != nil {
		t.Fatal(err)
	}
	if m.State != store.MachineOnline || m.SlotsAllowed != WorkerSlots {
		t.Errorf("machine = %+v; want online with %d slots", m, WorkerSlots)
	}
	r, tickets := onlyRun(t, st)
	if tickets[PlacedTicket].State != scheduler.StateBuilding {
		t.Errorf("tickets = %+v; want %s building", tickets, PlacedTicket)
	}
	evs, err := st.ListEvents(ctx, r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var placed scheduler.Placed
	for _, e := range evs {
		if e.Kind == scheduler.EventPlaced && e.Subject == PlacedTicket {
			if err := json.Unmarshal([]byte(e.Body), &placed); err != nil {
				t.Fatal(err)
			}
		}
	}
	if placed.Machine != scheduler.Conductor || !strings.Contains(placed.Why, PlacedWhy) {
		t.Errorf("placed = %+v; want the conductor saying %q", placed, PlacedWhy)
	}
}
