package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// remoteStore is the conductor's record of one leased ticket, as the check
// runner reads and writes it: the runner runs here, where the worktree
// is, and every request and result stays on the conductor.
type remoteStore struct {
	c      *Client
	lease  string
	ticket string
	// lost hears each refusal of the lease, so the job stops at the first
	// rather than the runner asking again under a lease it lost.
	lost func(error)
}

// heard passes err to lost when the conductor refused the lease.
func (s remoteStore) heard(err error) error {
	if errors.Is(err, ErrLease) && s.lost != nil {
		s.lost(err)
	}
	return err
}

func (s remoteStore) events(ctx context.Context, after int64) ([]store.Event, error) {
	evs, err := s.c.LeaseEvents(ctx, s.lease, after)
	if err != nil {
		return nil, s.heard(err)
	}
	out := make([]store.Event, len(evs))
	for i, e := range evs {
		out[i] = fromAPI(e)
	}
	return out, nil
}

// eventOf is an event of kind with body about the leased ticket, to record
// on the conductor.
func eventOf(kind, body string) store.Event { return store.Event{Kind: kind, Body: body} }

func fromAPI(e api.Event) store.Event {
	return store.Event{ID: e.ID, RunID: e.RunID, Kind: e.Kind, Subject: e.Subject, Body: e.Body, CreatedAt: e.At}
}

// ListEvents are the ticket's events after id after.
func (s remoteStore) ListEvents(ctx context.Context, _, after int64) ([]store.Event, error) {
	return s.events(ctx, after)
}

// LastEventID is the id of the ticket's newest event, 0 with none.
func (s remoteStore) LastEventID(ctx context.Context, _ int64) (int64, error) {
	evs, err := s.events(ctx, 0)
	if err != nil || len(evs) == 0 {
		return 0, err
	}
	return evs[len(evs)-1].ID, nil
}

// ListSubjectEvents are the ticket's events of kinds.
func (s remoteStore) ListSubjectEvents(ctx context.Context, _ int64, subject string, kinds ...string) ([]store.Event, error) {
	evs, err := s.events(ctx, 0)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(evs, func(e store.Event) bool { return e.Subject != subject || !slices.Contains(kinds, e.Kind) }), nil
}

// AppendEvent records e on the conductor.
func (s remoteStore) AppendEvent(ctx context.Context, e store.Event) (store.Event, error) {
	err := s.c.Event(ctx, &workerproto.EventReport{Lease: s.lease, Ticket: s.ticket, At: time.Now().UTC(), Event: e.Kind, Detail: e.Body})
	return e, s.heard(err)
}

// SendMessage hands a check's result to its asker's inbox on the
// conductor.
func (s remoteStore) SendMessage(ctx context.Context, m store.Message) (store.Message, error) {
	b, err := json.Marshal(map[string]string{"to": m.To, "body": m.Body})
	if err != nil {
		return m, fmt.Errorf("encode a check's message: %w", err)
	}
	err = s.c.Event(ctx, &workerproto.EventReport{Lease: s.lease, Ticket: s.ticket, At: time.Now().UTC(), Event: conductor.EventCheckMessage, Detail: string(b)})
	return m, s.heard(err)
}
