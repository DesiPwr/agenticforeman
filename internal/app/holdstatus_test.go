package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A queued ticket held with afm hold shows as held with
// who held it and why from the moment it is asked, not queued until the
// run's next poll carries the hold out. A hold already carried out is not
// shown twice, and a building ticket shows as building, its hold waiting.
func TestStatusShowsAHeldTicketAsHeld(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "XY-4083", State: scheduler.StateQueued, Waits: scheduler.WaitCapacity},
		{RunID: f.run.ID, Key: "XY-4084", State: scheduler.StateBuilding},
		{RunID: f.run.ID, Key: "XY-4085", State: scheduler.StateQueued, Waits: scheduler.WaitBuilder},
		{RunID: f.run.ID, Key: "XY-4086", State: scheduler.StateQueued, Waits: scheduler.WaitBuilder},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(kind, key string, h scheduler.HoldAsked) store.Event {
		t.Helper()
		body, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		e, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: key, Body: string(body)})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	ask(scheduler.EventHoldAsked, "XY-4083", scheduler.HoldAsked{By: "naresh", Reason: "decision 45 parked it"})
	ask(scheduler.EventHoldAsked, "XY-4084", scheduler.HoldAsked{By: "naresh", Reason: "wrong approach"})
	taken := ask(scheduler.EventHoldAsked, "XY-4085", scheduler.HoldAsked{By: "naresh", Reason: "old"})
	ask(scheduler.EventHeldByOperator, "XY-4085", scheduler.HoldAsked{By: "naresh", Reason: "old", Asked: taken.ID})

	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Text, "XY-4083  held by naresh: decision 45 parked it") || strings.Contains(st.Text, "XY-4083  "+scheduler.WaitCapacity) {
		t.Errorf("status %q, want XY-4083 held with its reason", st.Text)
	}
	want := map[string]struct{ state, waits string }{
		"XY-4083": {scheduler.StateHeld, "held by naresh: decision 45 parked it"},
		"XY-4084": {scheduler.StateBuilding, "wrong approach"},
		"XY-4085": {scheduler.StateQueued, scheduler.WaitBuilder},
		"XY-4086": {scheduler.StateQueued, scheduler.WaitBuilder},
	}
	for _, tk := range st.Tickets {
		if w, ok := want[tk.Key]; ok && (tk.State != w.state || !strings.Contains(tk.WaitReason, w.waits)) {
			t.Errorf("%s = %q waiting %q, want %q waiting %q", tk.Key, tk.State, tk.WaitReason, w.state, w.waits)
		}
	}
}
