package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.TicketHolder = (*backend)(nil)

// HoldTicket records an operator's hold of a queued or building ticket for
// its running run, which carries it out at its next poll: a
// building ticket's builder is stopped cleanly, its work kept, and either
// is held until afm resume brings it back. The rest of the run goes on.
func (b *backend) HoldTicket(ctx context.Context, ref api.RunRef, key string, o api.HoldOptions) (api.HoldResult, error) {
	var r store.Run
	var t store.Ticket
	var err error
	if ref == api.Latest {
		r, t, err = b.liveWith(ctx, key, scheduler.HoldsQueuedOrBuilding)
	} else {
		r, t, err = b.ticket(ctx, ref, key)
	}
	if err != nil {
		return api.HoldResult{}, err
	}
	if r.State != store.RunRunning {
		return api.HoldResult{}, fmt.Errorf("run %d is %s; afm hold holds a ticket in a running run (a stopped run starts nothing): %w", r.ID, r.State, api.ErrConflict)
	}
	if !scheduler.HoldsQueuedOrBuilding(t) {
		return api.HoldResult{}, fmt.Errorf("%s is %s in run %d; afm hold holds a queued, building or stalled ticket: %w", key, t.State, r.ID, api.ErrConflict)
	}
	body, err := json.Marshal(scheduler.HoldAsked{By: o.By, Reason: o.Reason})
	if err != nil {
		return api.HoldResult{}, fmt.Errorf("encode the hold of %s: %w", key, err)
	}
	if err := b.event(ctx, r.ID, scheduler.EventHoldAsked, key, string(body)); err != nil {
		return api.HoldResult{}, err
	}
	return api.HoldResult{Ticket: key, RunID: r.ID, By: o.By, Reason: o.Reason, Was: t.State}, nil
}
