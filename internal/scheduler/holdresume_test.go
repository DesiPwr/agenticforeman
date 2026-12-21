package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket held with afm hold and resumed with afm
// resume waited in the queue for a builder; the server restarted before it
// started, and the continued run held it again with the old hold's reason.
// The continued run read the hold's ask before the event saying it was
// carried out, and took it again. A second ask of the same hold, which
// found the ticket already held, was carried out only in the run's memory;
// afm resume now clears it durably.
func TestATicketHeldResumedAndContinuedAfterARestartIsQueuedNotHeld(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		asks int
	}{
		{"held once", 1},
		{"held twice before the run's poll", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			heldResumedRestarted(t, tc.asks)
		})
	}
}

func heldResumedRestarted(t *testing.T, asks int) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	first := r.scheduler(t, 1)
	first.d.Decisions = r.store
	planned(first, "DEV-1", "DEV-2")
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := runAsync(rctx, first)
	if key := started(t, r); key != "DEV-1" {
		t.Fatalf("%s started first, want DEV-1", key)
	}
	waitForTicket(t, r, "DEV-2", StateQueued, WaitBuilder)

	for range asks {
		askHold(t, r, "DEV-2", "its input file is not there yet")
	}
	isHeldByOperator(t, r, "DEV-2", "its input file is not there yet")
	passes(t, r, 3)

	held := r.ticket(t, "DEV-2")
	if _, err := ResumeTicket(ctx, r.tracker, r.store, "Todo", true, held,
		store.Resume{RunID: r.runID, TicketKey: "DEV-2", By: "naresh", Reason: held.Waits}); err != nil {
		t.Fatal(err)
	}
	resumedAt := lastEventID(t, r)
	waitForTicket(t, r, "DEV-2", StateQueued, WaitBuilder)

	// The server restarts before DEV-2 starts: DEV-1 still has the only
	// builder.
	cancel()
	if err := finish(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("first start = %v, want stopped by the restart", err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	cctx, ccancel := context.WithCancel(ctx)
	defer ccancel()
	done := runAsync(cctx, s)
	passes(t, r, 5)

	if tk := r.ticket(t, "DEV-2"); tk.State != StateQueued {
		t.Errorf("DEV-2 = %q waiting %q after the restart, want queued: afm resume brought it back", tk.State, tk.Waits)
	}
	evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-2", EventHeldByOperator)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.ID > resumedAt {
			t.Errorf("held by the operator again after the resume: %s", e.Body)
		}
	}
	ccancel()
	_ = finish(t, done)
}

// A hold a resume cleared no longer shows a queued ticket as held.
func TestWithAskedHoldsLeavesAClearedHoldOut(t *testing.T) {
	t.Parallel()
	ask := `{"by":"naresh","reason":"wait"}`
	for _, tc := range []struct {
		name string
		evs  []store.Event
		want string
	}{
		{"asked", []store.Event{{ID: 5, Kind: EventHoldAsked, Subject: "DEV-2", Body: ask}}, StateHeld},
		{"asked then cleared", []store.Event{
			{ID: 5, Kind: EventHoldAsked, Subject: "DEV-2", Body: ask},
			{ID: 9, Kind: EventHoldCleared, Subject: "DEV-2", Body: `{"by":"naresh","reason":"wait","asked":5}`},
		}, StateQueued},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := WithAskedHolds([]store.Ticket{{Key: "DEV-2", State: StateQueued}}, tc.evs)
			if got[0].State != tc.want {
				t.Errorf("DEV-2 shows %q, want %q", got[0].State, tc.want)
			}
		})
	}
}

// lastEventID is the ID of the newest event of the rig's run.
func lastEventID(t *testing.T, r *rig) int64 {
	t.Helper()
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].ID
}
