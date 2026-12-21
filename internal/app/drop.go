package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.TicketDropper = (*backend)(nil)

// DropTicket records an operator's drop of a queued, held or stalled
// ticket for its running run, which takes it out at its next poll
// and moves it back to the tracker's ready state, or,
// when the ticket has an open pull request, asks in the inbox instead.
func (b *backend) DropTicket(ctx context.Context, ref api.RunRef, key string, o api.DropOptions) (api.DropResult, error) {
	var r store.Run
	var t store.Ticket
	var err error
	if ref == api.Latest {
		r, t, err = b.liveWith(ctx, key, scheduler.Droppable)
	} else {
		r, t, err = b.ticket(ctx, ref, key)
	}
	if err != nil {
		return api.DropResult{}, err
	}
	if r.State != store.RunRunning {
		return api.DropResult{}, fmt.Errorf("run %d is %s; afm drop takes a ticket out of a running run: %w", r.ID, r.State, api.ErrConflict)
	}
	if !scheduler.Droppable(t) {
		return api.DropResult{}, fmt.Errorf("%s is %s in run %d; afm drop takes a queued, held or stalled ticket out (afm hold one building first): %w", key, t.State, r.ID, api.ErrConflict)
	}
	body, err := json.Marshal(scheduler.DropAsked{By: o.By, Reason: o.Reason})
	if err != nil {
		return api.DropResult{}, fmt.Errorf("encode the drop of %s: %w", key, err)
	}
	if err := b.event(ctx, r.ID, scheduler.EventDropAsked, key, string(body)); err != nil {
		return api.DropResult{}, err
	}
	return api.DropResult{Ticket: key, RunID: r.ID, By: o.By, Reason: o.Reason, Was: t.State, PR: t.PR}, nil
}
