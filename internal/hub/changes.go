package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events of a request to change a frozen contract (docs/design.md, Changing
// a frozen contract), each about a ticket: the asker's for the request and
// its decision, each paused consumer's for a pause and its acknowledgement.
// The conductor writes the rebuild events when it sends a consumer whose
// pull request is open back to building, and when that ends.
const (
	EventContractChangeRequested      = "contract_change_requested"
	EventContractChangeRefused        = "contract_change_refused"
	EventContractChangeAccepted       = "contract_change_accepted"
	EventContractPaused               = "contract_paused"
	EventContractPauseAcked           = "contract_pause_acked"
	EventContractChangeRebuild        = "contract_change_rebuild"
	EventContractChangeRebuilt        = "contract_change_rebuilt"
	EventContractChangeRebuildStopped = "contract_change_rebuild_stopped"
)

// ContractChangeEventKinds are every contract change event kind, for
// reading a ticket's history of them.
var ContractChangeEventKinds = []string{
	EventContractChangeRequested, EventContractChangeRefused, EventContractChangeAccepted,
	EventContractPaused, EventContractPauseAcked, EventContractChangeRebuild,
	EventContractChangeRebuilt, EventContractChangeRebuildStopped,
}

var changeStates = map[string]string{
	EventContractChangeRequested: "requested", EventContractChangeRefused: "refused",
	EventContractChangeAccepted: "accepted", EventContractPaused: "paused", EventContractChangeRebuild: "rebuilding",
	EventContractChangeRebuilt: "rebuilt", EventContractChangeRebuildStopped: "rebuild_stopped",
}

// ContractChangeState reads a ticket's events, oldest first, and returns
// where it stands on a contract change now, or "" when it has none. The
// events are the record, so a UI and afm agree without a second copy. An
// acknowledgement moves a paused ticket to adapted once no pause is left
// open; one made during a rebuild leaves it rebuilding until that ends.
func ContractChangeState(evs []store.Event) string {
	state := ""
	for _, e := range evs {
		if e.Kind == EventContractPauseAcked {
			var b pauseAckedEvent
			if err := json.Unmarshal([]byte(e.Body), &b); err == nil && b.Open == 0 && state == "paused" {
				state = "adapted"
			}
			continue
		}
		if st, ok := changeStates[e.Kind]; ok {
			state = st
		}
	}
	return state
}

// pauseAckedEvent is a contract_pause_acked body. Open is how many of the
// ticket's pauses are still unacknowledged after this one.
type pauseAckedEvent struct {
	Message   int64  `json:"message"`
	Surface   string `json:"surface"`
	ToVersion int    `json:"to_version"`
	Open      int    `json:"open"`
}

// pauseAcked writes a contract_pause_acked event when the message an agent
// acknowledged lifted one of its ticket's pauses. open are the ticket's
// pauses as they stood before the acknowledgement.
func (s *Server) pauseAcked(ctx context.Context, open []store.Pause, message int64) error {
	i := slices.IndexFunc(open, func(p store.Pause) bool { return p.MessageID == message })
	if i < 0 {
		return nil
	}
	p := open[i]
	shown, err := s.show(ctx, p.Repo, p.Surface)
	if err != nil {
		return err
	}
	return s.appendEvent(ctx, EventContractPauseAcked, s.id.Ticket,
		pauseAckedEvent{Message: message, Surface: shown, ToVersion: p.ToVersion, Open: len(open) - 1})
}

type changeArgs struct {
	Surface string `json:"surface"`
	Change  string `json:"change"`
	Reason  string `json:"reason"`
}

type changeOut struct {
	Request     int64    `json:"request"`
	Surface     string   `json:"surface"`
	FromVersion int      `json:"from_version"`
	State       string   `json:"state"`
	ToVersion   int      `json:"to_version,omitempty"`
	Paused      []string `json:"paused,omitempty"`
}

type changeEvent struct {
	Request     int64    `json:"request"`
	Surface     string   `json:"surface"`
	FromVersion int      `json:"from_version"`
	ToVersion   int      `json:"to_version,omitempty"`
	Change      string   `json:"change,omitempty"`
	Reason      string   `json:"reason"`
	Agent       string   `json:"agent,omitempty"`
	Paused      []string `json:"paused,omitempty"`
	ByConductor bool     `json:"by_conductor,omitempty"`
}

// contractChange records a builder's request to change a frozen contract its
// ticket consumes or produces, for the architect to decide.
func contractChange(ctx context.Context, s *Server, a changeArgs) (any, error) {
	if s.id.Ticket == "" {
		return nil, errors.New("a change request is made for a ticket, and this agent has none")
	}
	if err := need("surface", a.Surface, "change", a.Change, "reason", a.Reason); err != nil {
		return nil, err
	}
	ref, err := s.ref(ctx, a.Surface)
	if err != nil {
		return nil, err
	}
	cv, err := s.st.FrozenContract(ctx, s.id.RunID, ref)
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	if err := s.buildsOn(ctx, ref); err != nil {
		return nil, err
	}
	c, err := s.st.RequestContractChange(ctx, store.ContractChange{RunID: s.id.RunID, Repo: cv.Repo, Surface: cv.Surface, TicketKey: s.id.Ticket,
		Agent: s.id.Agent, FromVersion: cv.Version, Change: a.Change, Reason: a.Reason})
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	shown, err := s.show(ctx, c.Repo, c.Surface)
	if err != nil {
		return nil, err
	}
	ev := changeEvent{Request: c.ID, Surface: shown, FromVersion: c.FromVersion, Change: c.Change, Reason: c.Reason, Agent: c.Agent}
	if err := s.appendEvent(ctx, EventContractChangeRequested, c.TicketKey, ev); err != nil {
		return nil, err
	}
	return changeOut{Request: c.ID, Surface: c.Surface, FromVersion: c.FromVersion, State: c.State}, nil
}

// buildsOn refuses a surface the agent's ticket neither consumes nor
// produces: only those whose work depends on a contract may ask to change it.
func (s *Server) buildsOn(ctx context.Context, surface string) error {
	for _, list := range []func(context.Context, int64, string) ([]string, error){s.st.ConsumersOf, s.st.ProducersOf} {
		keys, err := list(ctx, s.id.RunID, surface)
		if err != nil {
			return err //nolint:wrapcheck // store errors say what failed
		}
		if slices.Contains(keys, s.id.Ticket) {
			return nil
		}
	}
	return fmt.Errorf("%s neither consumes nor produces %s", s.id.Ticket, surface)
}

type changeDecideArgs struct {
	Request int64  `json:"request"`
	Accept  *bool  `json:"accept"`
	Reason  string `json:"reason"`
	Text    string `json:"text"`
}

// contractChangeDecide refuses a change request with the alternative the
// asker should take, or accepts it and publishes text as the next version,
// frozen at once so every consumer is paused with the difference.
func contractChangeDecide(ctx context.Context, s *Server, a changeDecideArgs) (any, error) {
	if err := needID("request", a.Request); err != nil {
		return nil, err
	}
	if a.Accept == nil {
		return nil, errors.New("argument accept is required")
	}
	if err := need("reason", a.Reason); err != nil {
		return nil, err
	}
	c, err := s.st.ContractChangeByID(ctx, s.id.RunID, a.Request)
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	if c.State != store.ChangeRequested {
		return nil, fmt.Errorf("change request %d is %s already", c.ID, c.State)
	}
	if !*a.Accept {
		return s.refuseChange(ctx, c, a.Reason)
	}
	if err := need("text", a.Text); err != nil {
		return nil, err
	}
	return s.acceptChange(ctx, c, a.Reason, a.Text)
}

// show is a surface as the run shows it in events and the timeline:
// repo:name in a run of several repos, the name alone in one.
func (s *Server) show(ctx context.Context, repo, name string) (string, error) {
	return s.st.ShowSurface(ctx, s.id.RunID, repo, name) //nolint:wrapcheck // store errors say what failed
}

func (s *Server) refuseChange(ctx context.Context, c store.ContractChange, reason string) (any, error) {
	if err := s.st.DecideContractChange(ctx, s.id.RunID, c.ID, store.ChangeRefused, reason, 0); err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	shown, err := s.show(ctx, c.Repo, c.Surface)
	if err != nil {
		return nil, err
	}
	ev := changeEvent{Request: c.ID, Surface: shown, FromVersion: c.FromVersion, Reason: reason, Agent: s.id.Agent}
	if err := s.appendEvent(ctx, EventContractChangeRefused, c.TicketKey, ev); err != nil {
		return nil, err
	}
	return changeOut{Request: c.ID, Surface: c.Surface, FromVersion: c.FromVersion, State: store.ChangeRefused}, nil
}

// acceptChange publishes the architect's new version over the one the
// request was made against: the version, its freeze, the consumers' pauses
// and the decision are one store transaction, so a failure leaves the
// request requested and decidable again. A request whose version is no
// longer frozen is stale and is refused, saying so: the asker asks again
// against the new version if the change is still needed.
func (s *Server) acceptChange(ctx context.Context, c store.ContractChange, reason, text string) (any, error) {
	consumers, err := s.st.ConsumersOf(ctx, s.id.RunID, store.SurfaceRef(c.Repo, c.Surface))
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	shown, err := s.show(ctx, c.Repo, c.Surface)
	if err != nil {
		return nil, err
	}
	// The store records the acceptance and then each pause's event with the
	// pauses, so an asker that also consumes the surface ends paused, and a
	// rebuild the pause starts cannot record its events ahead of it.
	got, paused, err := s.st.AcceptContractChange(ctx, s.id.RunID, c.ID, s.id.Agent, text, reason,
		func(from, cur store.ContractVersion) []store.PauseSend {
			return s.pausesFor(consumers, from, cur, shown)
		},
		func(got store.ContractChange, paused []string) store.Event {
			return s.event(EventContractChangeAccepted, c.TicketKey, changeEvent{Request: c.ID, Surface: shown,
				FromVersion: c.FromVersion, ToVersion: got.ToVersion, Reason: reason, Paused: paused, Agent: s.id.Agent})
		})
	if errors.Is(err, store.ErrStaleFreeze) {
		return s.refuseStale(ctx, c)
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return changeOut{Request: c.ID, Surface: c.Surface, FromVersion: c.FromVersion, State: store.ChangeAccepted,
		ToVersion: got.ToVersion, Paused: paused}, nil
}

// refuseStale refuses a request made against a version no longer frozen.
func (s *Server) refuseStale(ctx context.Context, c store.ContractChange) (any, error) {
	cur, err := s.st.FrozenContract(ctx, s.id.RunID, store.SurfaceRef(c.Repo, c.Surface))
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	why := fmt.Sprintf("the request was made against v%d, but v%d is frozen now; read v%d and ask again if the change is still needed",
		c.FromVersion, cur.Version, cur.Version)
	return s.refuseChange(ctx, c, why)
}

type pausedEvent struct {
	Surface     string `json:"surface"`
	FromVersion int    `json:"from_version"`
	ToVersion   int    `json:"to_version"`
}

// freezeOver freezes version over old, pausing every consumer of the
// surface with the difference. The store writes each ticket's
// contract_paused event with its pause: written after, the conductor could
// rebuild a paused ticket and record that before the pause's event, leaving
// the ticket's state paused for good.
func (s *Server) freezeOver(ctx context.Context, old store.ContractVersion, version int) ([]string, error) {
	shown, err := s.show(ctx, old.Repo, old.Surface)
	if err != nil {
		return nil, err
	}
	pauses, err := s.consumerPauses(ctx, old, version, shown)
	if err != nil {
		return nil, err
	}
	paused, err := s.st.FreezeContractPausing(ctx, s.id.RunID, store.SurfaceRef(old.Repo, old.Surface), version, old.Version, pauses)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	return paused, nil
}

// event builds an event for the store to record in a transaction. Its
// bodies are structs of strings, numbers and lists of them, which always
// encode.
func (s *Server) event(kind, subject string, v any) store.Event {
	body, _ := json.Marshal(v)
	return store.Event{RunID: s.id.RunID, Kind: kind, Subject: subject, Body: string(body)}
}
