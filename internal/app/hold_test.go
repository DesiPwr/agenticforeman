package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Afm hold records the hold of a queued or building ticket for
// its running run to carry out at its next poll; a ticket past building,
// or a run not running, is refused.
func TestHoldTicketAsksTheRunningRunToHoldIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	b := &backend{st: st}
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-1", State: scheduler.StateBuilding},
		{RunID: r.ID, Key: "DEV-2", State: scheduler.StateQueued, Waits: scheduler.WaitBuilder},
		{RunID: r.ID, Key: "DEV-3", State: scheduler.StateReview, PR: 7},
	} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		got, err := b.HoldTicket(ctx, api.RunRef(r.ID), key, api.HoldOptions{Reason: "wrong approach", By: "naresh"})
		if err != nil || got.RunID != r.ID || got.Ticket != key || got.By != "naresh" {
			t.Errorf("HoldTicket(%s) = %+v, %v", key, got, err)
		}
	}
	evs, err := st.ListKindEvents(ctx, r.ID, scheduler.EventHoldAsked)
	if err != nil || len(evs) != 2 || evs[0].Subject != "DEV-1" {
		t.Fatalf("hold events = %+v, %v; want DEV-1 and DEV-2", evs, err)
	}
	var h scheduler.HoldAsked
	if err := json.Unmarshal([]byte(evs[0].Body), &h); err != nil || h.By != "naresh" || h.Reason != "wrong approach" {
		t.Errorf("hold body = %+v, %v", h, err)
	}
	if _, err := b.HoldTicket(ctx, api.RunRef(r.ID), "DEV-3", api.HoldOptions{Reason: "x", By: "naresh"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("holding a ticket in review: err = %v, want a conflict", err)
	}
	if err := st.SetRunState(ctx, r.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	if _, err := b.HoldTicket(ctx, api.RunRef(r.ID), "DEV-2", api.HoldOptions{Reason: "x", By: "naresh"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("holding in a stopped run: err = %v, want a conflict", err)
	}
}
