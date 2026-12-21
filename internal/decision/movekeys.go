package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrNotTicket refuses a move to a decision number that names no ticket a
// ticket request of the run files or will file, such as the decision that
// proposed a question ticket.
var ErrNotTicket = errors.New("not a ticket")

// MoveStore is what resolving a move's targets needs. *store.Store is one.
type MoveStore interface {
	RequestStore
	PersonDecisionByID(ctx context.Context, id int64) (store.PersonDecision, error)
}

// ResolveMoves is r with each decision number it moves to checked: one
// naming a ticket request of run runID that files a ticket becomes that
// ticket's key once it is filed, and stays the number while the request is
// pending. Any other number is refused, wrapping ErrNotTicket, saying why.
// Tracker keys pass as given: only the tracker can say they exist.
func ResolveMoves(ctx context.Context, st MoveStore, runID int64, r Request) (Request, error) {
	moveTo := slices.Clone(r.MoveTo)
	var refused []string
	for i, k := range moveTo {
		n, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		key, why, err := moveTarget(ctx, st, runID, n)
		if err != nil {
			return r, err
		}
		switch {
		case why != "":
			refused = append(refused, fmt.Sprintf("move_to names %d, but %s", n, why))
		case key != "":
			moveTo[i] = key
		}
	}
	if len(refused) > 0 {
		return r, fmt.Errorf("%s: %w; name the tracker key of the ticket it moves to, or the decision number "+
			"a ticket_request of this run returned for a ticket it files", strings.Join(refused, "; "), ErrNotTicket)
	}
	r.MoveTo = moveTo
	return r, nil
}

// moveTarget is the key of the ticket decision id's request filed; "" with
// no reason while it is pending; or why id names no ticket it files.
func moveTarget(ctx context.Context, st MoveStore, runID, id int64) (key, why string, err error) {
	d, err := st.PersonDecisionByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Sprintf("there is no decision %d", id), nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read decision %d: %w", id, err)
	}
	if d.RunID != runID {
		return "", fmt.Sprintf("decision %d is another run's", id), nil
	}
	r, err := RequestOf(ctx, st, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Sprintf("decision %d is not a ticket request: it asks %q", id, d.Question), nil
	}
	if err != nil {
		return "", "", err
	}
	if r.Criterion != "" && len(r.MoveTo) > 0 {
		return "", fmt.Sprintf("decision %d's request files no ticket: it moves a criterion to %s", id, strings.Join(r.MoveTo, ", ")), nil
	}
	if key, err = FiledTicket(ctx, st, id); err != nil || key != "" {
		return key, "", err
	}
	switch {
	case d.State != store.PersonDecisionOpen && d.Answer != RequestApply:
		return "", fmt.Sprintf("decision %d was answered %q, so its request files no ticket", id, d.Options[d.Answer-1]), nil
	case !d.AppliedAt.IsZero():
		return "", fmt.Sprintf("decision %d was applied and filed no ticket", id), nil
	}
	return "", "", nil
}

// PendingMoves are the decision numbers r still moves to, in order: each a
// ticket request whose ticket is not filed yet.
func (r Request) PendingMoves() []int64 {
	var out []int64
	for _, k := range r.MoveTo {
		if n, err := strconv.ParseInt(k, 10, 64); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// MoveKeys are the tracker keys r moves to, in order.
func (r Request) MoveKeys() []string {
	var out []string
	for _, k := range r.MoveTo {
		if _, err := strconv.ParseInt(k, 10, 64); err != nil {
			out = append(out, k)
		}
	}
	return out
}

// moveNames names each ticket r moves to: its key, or for a pending
// request the ticket it files, in words.
func (r Request) moveNames() []string {
	out := make([]string, len(r.MoveTo))
	for i, k := range r.MoveTo {
		out[i] = k
		if _, err := strconv.ParseInt(k, 10, 64); err == nil {
			out[i] = "the ticket decision " + k + " files"
		}
	}
	return out
}

// The hub asks the conductor which tracker keys a builder's request moves
// to it can read, since only the conductor holds the tracker; it answers
// at its next poll.
const (
	EventKeysAsked = "ticket_keys_asked"
	EventKeysRead  = "ticket_keys_read"
)

// KeysAsked is an EventKeysAsked body: the keys, and who asked.
type KeysAsked struct {
	Agent  string   `json:"agent"`
	Ticket string   `json:"ticket"`
	Keys   []string `json:"keys"`
}

// KeyAsk is an ask still waiting for its answer; ID is its event's.
type KeyAsk struct {
	ID int64
	KeysAsked
}

// KeysRead is an EventKeysRead body: the ask it answers, and each key the
// tracker could not read, with why.
type KeysRead struct {
	Asked      int64           `json:"asked"`
	Unreadable []UnreadableKey `json:"unreadable,omitempty"`
}

// UnreadableKey is a key the tracker could not read, and why.
type UnreadableKey struct {
	Key string `json:"key"`
	Why string `json:"why"`
}

// EventStore appends events. *store.Store is one.
type EventStore interface {
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
}

// EventLister lists a run's events by kind. *store.Store is one.
type EventLister interface {
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
}

// AskKeys records an ask for keys, returning its event id.
func AskKeys(ctx context.Context, st EventStore, runID int64, ticket, agent string, keys []string) (int64, error) {
	b, err := json.Marshal(KeysAsked{Agent: agent, Ticket: ticket, Keys: keys})
	if err != nil {
		return 0, fmt.Errorf("encode the keys asked: %w", err)
	}
	e, err := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventKeysAsked, Subject: ticket, Body: string(b)})
	if err != nil {
		return 0, fmt.Errorf("ask which keys the tracker reads: %w", err)
	}
	return e.ID, nil
}

// AnswerKeys records the conductor's answer to an ask.
func AnswerKeys(ctx context.Context, st EventStore, runID int64, k KeysRead) error {
	b, err := json.Marshal(k)
	if err != nil {
		return fmt.Errorf("encode the keys read: %w", err)
	}
	if _, err := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventKeysRead, Subject: strconv.FormatInt(k.Asked, 10), Body: string(b)}); err != nil {
		return fmt.Errorf("answer which keys the tracker reads: %w", err)
	}
	return nil
}

// KeysAnswer is the answer to ask asked, false while there is none.
func KeysAnswer(ctx context.Context, st EventLister, runID, asked int64) (KeysRead, bool, error) {
	answers, err := keyAnswers(ctx, st, runID)
	if err != nil {
		return KeysRead{}, false, err
	}
	k, ok := answers[asked]
	return k, ok, nil
}

// UnansweredKeyAsks are the run's asks with no answer, oldest first.
func UnansweredKeyAsks(ctx context.Context, st EventLister, runID int64) ([]KeyAsk, error) {
	answers, err := keyAnswers(ctx, st, runID)
	if err != nil {
		return nil, err
	}
	evs, err := st.ListKindEvents(ctx, runID, EventKeysAsked)
	if err != nil {
		return nil, fmt.Errorf("list the keys asked: %w", err)
	}
	var out []KeyAsk
	for _, e := range evs {
		var a KeysAsked
		if _, done := answers[e.ID]; done || json.Unmarshal([]byte(e.Body), &a) != nil {
			continue
		}
		out = append(out, KeyAsk{ID: e.ID, KeysAsked: a})
	}
	return out, nil
}

func keyAnswers(ctx context.Context, st EventLister, runID int64) (map[int64]KeysRead, error) {
	evs, err := st.ListKindEvents(ctx, runID, EventKeysRead)
	if err != nil {
		return nil, fmt.Errorf("list the keys read: %w", err)
	}
	out := map[int64]KeysRead{}
	for _, e := range evs {
		var k KeysRead
		if json.Unmarshal([]byte(e.Body), &k) == nil {
			out[k.Asked] = k
		}
	}
	return out, nil
}
