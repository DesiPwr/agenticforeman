package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events written to a held or stalled ticket's run when its item leaves
// the inbox. Each body is a heldCleared.
const (
	// EventHeldSuperseded: a resume or a newer plan of the ticket took its
	// place.
	EventHeldSuperseded = "held_superseded"
	// EventHeldDismissed: a person dismissed it.
	EventHeldDismissed = "held_dismissed"
)

type heldCleared struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// waitingStates are the states a ticket's inbox item is shown in.
var waitingStates = []string{scheduler.StateHeld, scheduler.StateStalled}

// heldID is the inbox ID of a held or stalled ticket's item.
func heldID(runID int64, key string) string { return fmt.Sprintf("%d:%s", runID, key) }

// supersedeHeld clears from the inbox key's held and stalled entries in
// every run but except, saying why on each one's timeline. A newer attempt
// at the ticket makes them stale.
func supersedeHeld(ctx context.Context, st *store.Store, key string, except int64, by, reason string) error {
	ts, err := st.TicketInRuns(ctx, key, waitingStates...)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	for _, t := range ts {
		if t.RunID == except {
			continue
		}
		if err := clearHeld(ctx, st, store.HeldClear{RunID: t.RunID, TicketKey: key, Kind: store.ClearSuperseded, Reason: reason, By: by}); err != nil {
			return err
		}
	}
	return nil
}

// clearHeld keeps c and, when it is new, records it on the ticket's run.
func clearHeld(ctx context.Context, st *store.Store, c store.HeldClear) error {
	fresh, err := st.ClearHeld(ctx, c)
	if err != nil || !fresh {
		return err //nolint:wrapcheck // store errors say what failed
	}
	kind := EventHeldSuperseded
	if c.Kind == store.ClearDismissed {
		kind = EventHeldDismissed
	}
	body, err := json.Marshal(heldCleared{By: c.By, Reason: c.Reason})
	if err != nil {
		return fmt.Errorf("encode the clear of %s: %w", c.TicketKey, err)
	}
	_, err = st.AppendEvent(ctx, store.Event{RunID: c.RunID, Kind: kind, Subject: c.TicketKey, Body: string(body)})
	return err //nolint:wrapcheck // as above
}

// DismissInbox takes a held or stalled ticket's item out of the inbox for
// the reason a person gives. The ticket stays as it is.
func (b *backend) DismissInbox(ctx context.Context, id string, o api.DismissOptions) (api.DismissResult, error) {
	run, key, ok := strings.Cut(id, ":")
	runID, err := strconv.ParseInt(run, 10, 64)
	if !ok || err != nil || key == "" {
		return api.DismissResult{}, fmt.Errorf("%q is not an inbox item id, <run>:<ticket>: %w", id, api.ErrInvalid)
	}
	if key == scheduler.TrackerFilingSubject {
		return b.clearFiling(ctx, runID, o)
	}
	t, err := b.st.GetTicket(ctx, runID, key)
	if errors.Is(err, store.ErrNotFound) {
		return api.DismissResult{}, fmt.Errorf("run %d has no %s: %w", runID, key, api.ErrNotFound)
	}
	if err != nil {
		return api.DismissResult{}, err //nolint:wrapcheck // store errors say what failed
	}
	if t.State != scheduler.StateHeld && t.State != scheduler.StateStalled {
		return api.DismissResult{}, fmt.Errorf("%s is %s in run %d, not held or stalled: %w", key, t.State, runID, api.ErrConflict)
	}
	cleared, err := b.st.HeldCleared(ctx, runID)
	if err != nil {
		return api.DismissResult{}, err //nolint:wrapcheck // as above
	}
	if c, done := cleared[key]; done {
		return api.DismissResult{}, fmt.Errorf("%s in run %d already left the inbox, %s: %w", key, runID, c.Kind, api.ErrConflict)
	}
	c := store.HeldClear{RunID: runID, TicketKey: key, Kind: store.ClearDismissed, Reason: o.Reason, By: o.By}
	if err := clearHeld(ctx, b.st, c); err != nil {
		return api.DismissResult{}, err
	}
	return api.DismissResult{ID: id, RunID: runID, Ticket: key, By: o.By, Reason: o.Reason}, nil
}
