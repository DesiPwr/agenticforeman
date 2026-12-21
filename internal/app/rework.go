package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.Reworker = (*backend)(nil)

// EventReworkAsked is written to the run that has a ticket's pull request
// open when a person sends it back to its builder. Its body is a
// reworkAsked.
const EventReworkAsked = "rework_asked"

type reworkAsked struct {
	By   string `json:"by"`
	Note string `json:"note"`
	PR   int    `json:"pr"`
}

// Rework keeps a person's note for the run that has the ticket's pull
// request open, which sends it back to the builder at its next poll as one
// more round of the requested-changes flow. A person cannot request changes
// on their own pull request, and afm opens them as the operator, so this is
// how the operator asks. A stopped run is continued first to take it. A
// ticket whose pull request is not open, or whose run cannot run to take
// it, is refused and nothing is sent.
func (b *backend) Rework(ctx context.Context, ref api.RunRef, key string, o api.ReworkOptions) (api.ReworkResult, error) {
	if o.Note = strings.TrimSpace(o.Note); o.Note == "" {
		return api.ReworkResult{}, fmt.Errorf("a note for the builder is required: %w", api.ErrInvalid)
	}
	r, t, err := b.reworkTicket(ctx, ref, key)
	if err != nil {
		return api.ReworkResult{}, err
	}
	if t, err = b.recoverPR(ctx, r, t); err != nil {
		return api.ReworkResult{}, err
	}
	// A stopped run is continued first, so it is there to take the rework.
	if prOpen(t) && r.State == store.RunStopped {
		if _, err := b.ContinueRun(ctx, api.RunRef(r.ID), api.ContinueOptions{}); err != nil {
			return api.ReworkResult{}, fmt.Errorf("run %d is stopped and could not be continued to take %s back: %w", r.ID, key, err)
		}
		r.State = store.RunRunning
	}
	if err := reworkable(r, t); err != nil {
		return api.ReworkResult{}, err
	}
	made, err := b.st.ListSubjectEvents(ctx, r.ID, key, scheduler.EventChangesRound)
	if err != nil {
		return api.ReworkResult{}, err //nolint:wrapcheck // store errors say what failed
	}
	if _, err := b.st.RequestRework(ctx, store.Rework{RunID: r.ID, TicketKey: key, By: o.By, Note: o.Note, PR: t.PR}); err != nil {
		return api.ReworkResult{}, err //nolint:wrapcheck // as above
	}
	body, err := json.Marshal(reworkAsked{By: o.By, Note: o.Note, PR: t.PR})
	if err != nil {
		return api.ReworkResult{}, fmt.Errorf("encode the rework of %s: %w", key, err)
	}
	if err := b.event(ctx, r.ID, EventReworkAsked, key, string(body)); err != nil {
		return api.ReworkResult{}, err
	}
	return api.ReworkResult{Ticket: key, RunID: r.ID, PR: t.PR, By: o.By, Note: o.Note, Round: len(made) + 1,
		Rounds: scheduler.DefaultChangeRounds}, nil
}

// reworkTicket finds the ticket a rework names: in the run named, or the
// newest run that has it.
func (b *backend) reworkTicket(ctx context.Context, ref api.RunRef, key string) (store.Run, store.Ticket, error) {
	if ref != api.Latest {
		return b.ticket(ctx, ref, key)
	}
	r, t, err := b.newestWith(ctx, key)
	return r, t, apiErr(err)
}

// prOpen reports whether the ticket's pull request is open as afm last saw
// it: in review, or held or stalled for a person after it opened, which the
// run sends back to its builder all the same.
func prOpen(t store.Ticket) bool {
	switch t.State {
	case scheduler.StateReview, scheduler.StateHeld, scheduler.StateStalled:
		return t.PR != 0
	}
	return false
}

// reworkable refuses a ticket whose pull request is not open, or whose run
// is not running and so cannot send it back.
func reworkable(r store.Run, t store.Ticket) error {
	switch {
	case t.State == scheduler.StateDone && t.PR != 0:
		return fmt.Errorf("%s's pull request %d is merged; afm sends back only an open pull request: %w", t.Key, t.PR, api.ErrConflict)
	case t.State == scheduler.StateClosed && t.PR != 0:
		return fmt.Errorf("%s's pull request %d is closed; afm sends back only an open pull request: %w", t.Key, t.PR, api.ErrConflict)
	case !prOpen(t):
		return fmt.Errorf("%s has no open pull request in run %d (it is %s): %w", t.Key, r.ID, t.State, api.ErrConflict)
	case !runLive(r):
		return fmt.Errorf("run %d is %s, so no builder can take %s back: %w", r.ID, r.State, t.Key, api.ErrConflict)
	}
	return nil
}
