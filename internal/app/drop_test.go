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

// dropRun is a running run with DEV-1 held, DEV-2 queued, DEV-3 building
// and DEV-4 held with pull request #7 open.
func dropRun(t *testing.T) (*backend, store.Run) {
	t.Helper()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "naresh", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-1", State: scheduler.StateHeld, Waits: "held by naresh: x"},
		{RunID: r.ID, Key: "DEV-2", State: scheduler.StateQueued, Waits: scheduler.WaitBuilder},
		{RunID: r.ID, Key: "DEV-3", State: scheduler.StateBuilding},
		{RunID: r.ID, Key: "DEV-4", State: scheduler.StateHeld, PR: 7},
	} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	return &backend{st: st}, r
}

// Afm drop records the drop of a queued or held ticket, by whom
// and why, for its running run to carry out at its next poll; a ticket
// building or past it, or a run not running, is refused. One with an open
// pull request is told it is asked about in the inbox.
func TestDropTicketAsksTheRunningRunToDropIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, r := dropRun(t)
	st := b.st
	for _, key := range []string{"DEV-1", "DEV-2"} {
		got, err := b.DropTicket(ctx, api.RunRef(r.ID), key, api.DropOptions{Reason: "closed as WONT DO", By: "naresh"})
		if err != nil || got.RunID != r.ID || got.Ticket != key || got.By != "naresh" || got.PR != 0 {
			t.Errorf("DropTicket(%s) = %+v, %v", key, got, err)
		}
	}
	if got, err := b.DropTicket(ctx, api.RunRef(r.ID), "DEV-4", api.DropOptions{Reason: "x", By: "naresh"}); err != nil || got.PR != 7 {
		t.Errorf("DropTicket(DEV-4) = %+v, %v; want its open pull request named", got, err)
	}
	evs, err := st.ListKindEvents(ctx, r.ID, scheduler.EventDropAsked)
	if err != nil || len(evs) != 3 || evs[0].Subject != "DEV-1" {
		t.Fatalf("drop events = %+v, %v; want DEV-1, DEV-2 and DEV-4", evs, err)
	}
	var h scheduler.DropAsked
	if err := json.Unmarshal([]byte(evs[0].Body), &h); err != nil || h.By != "naresh" || h.Reason != "closed as WONT DO" {
		t.Errorf("drop body = %+v, %v", h, err)
	}
	if _, err := b.DropTicket(ctx, api.RunRef(r.ID), "DEV-3", api.DropOptions{Reason: "x", By: "naresh"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("dropping a building ticket: err = %v, want a conflict", err)
	}
	if err := st.SetRunState(ctx, r.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DropTicket(ctx, api.RunRef(r.ID), "DEV-2", api.DropOptions{Reason: "x", By: "naresh"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("dropping in a stopped run: err = %v, want a conflict", err)
	}
}

// Afm drop and afm hold take a stalled ticket, as a web
// ticket is when its repo is not in the run.
func TestDropAndHoldTakeAStalledTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, r := dropRun(t)
	if err := b.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-4847", State: scheduler.StateStalled, Branch: "afm/xy-4847"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.HoldTicket(ctx, api.RunRef(r.ID), "XY-4847", api.HoldOptions{Reason: "wrong repo", By: "naresh"}); err != nil {
		t.Errorf("holding a stalled ticket = %v, want it asked of the run", err)
	}
	if _, err := b.DropTicket(ctx, api.RunRef(r.ID), "XY-4847", api.DropOptions{Reason: "wrong repo", By: "naresh"}); err != nil {
		t.Errorf("dropping a stalled ticket = %v, want it asked of the run", err)
	}
}
