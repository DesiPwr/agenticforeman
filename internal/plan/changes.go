package plan

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// RulingAccepted is a change request the architect accepted, publishing a
// new contract version.
const RulingAccepted = "accepted"

// ChangeRequest is a builder's request to change a frozen contract, with its
// ticket and the tickets that build against the surface.
type ChangeRequest struct {
	Change    store.ContractChange
	Ticket    Ticket
	Consumers []Ticket
}

// DecideChange has the architect refuse a change request with an
// alternative, or accept it and publish the new version, in fresh turns
// through the hub's tools, and tells the asker. One left undecided is
// refused by the conductor, as claims are.
func (a *Architect) DecideChange(ctx context.Context, cr ChangeRequest) (Ruling, error) {
	c := cr.Change
	cv, err := a.rec.FrozenContract(ctx, a.cfg.RunID, store.SurfaceRef(c.Repo, c.Surface))
	if err != nil {
		return Ruling{}, fmt.Errorf("read the frozen contract: %w", err)
	}
	question := fmt.Sprintf("Accept or refuse %s's request %d to change the %s contract v%d?", c.TicketKey, c.ID, c.Surface, c.FromVersion)
	reply := fmt.Sprintf("Call contract_change_decide(request %d, accept false, reason: the alternative the asker should take), "+
		"or contract_change_decide(request %d, accept true, reason, text: the whole new contract). "+
		"Accepting freezes it at once and pauses every consumer. Then end your reply with one line: Reason: <one or two sentences>.", c.ID, c.ID)
	tickets := []string{c.TicketKey}
	for _, t := range cr.Consumers {
		if t.Key != c.TicketKey {
			tickets = append(tickets, t.Key)
		}
	}
	q := ask{kind: store.DecisionChange, question: question, body: changeBody(question, cr, cv), reply: reply, tickets: tickets}
	ru, err := a.broker(ctx, q, "",
		func(ctx context.Context, _ string) (Ruling, bool, error) { return a.changeRuling(ctx, c) },
		refused(func(ctx context.Context) error { return a.refuseChange(ctx, c) }))
	if err != nil {
		return Ruling{}, err
	}
	return ru, a.tell(ctx, cmp.Or(c.Agent, hub.BuilderName(c.TicketKey)), changeMessage(c, ru))
}

func changeBody(question string, cr ChangeRequest, cv store.ContractVersion) string {
	c := cr.Change
	var b strings.Builder
	b.WriteString(question + "\nRefuse it when an alternative avoids breaking the consumers; accept it when the change is needed.\n")
	fmt.Fprintf(&b, "\nAsked by %s (%s: %s)\nThe change: %s\nWhy: %s\n", c.Agent, cr.Ticket.Key, cr.Ticket.Title, c.Change, c.Reason)
	b.WriteString("\nConsumers, each paused if you accept:\n")
	for _, t := range cr.Consumers {
		fmt.Fprintf(&b, "- %s: %s\n", t.Key, t.Title)
	}
	none(&b, len(cr.Consumers))
	fmt.Fprintf(&b, "\nThe frozen contract, v%d:\n%s\n", cv.Version, cv.Body)
	return b.String()
}

// changeRuling reads what the architect's turn did to the request.
func (a *Architect) changeRuling(ctx context.Context, c store.ContractChange) (Ruling, bool, error) {
	got, err := a.rec.ContractChangeByID(ctx, a.cfg.RunID, c.ID)
	if err != nil {
		return Ruling{}, false, fmt.Errorf("read the change request: %w", err)
	}
	switch got.State {
	case store.ChangeAccepted:
		return Ruling{Decision: RulingAccepted, Reason: got.Decision, Version: got.ToVersion}, true, nil
	case store.ChangeRefused:
		return Ruling{Decision: RulingRefused, Reason: got.Decision}, true, nil
	}
	return Ruling{}, false, nil
}

// refuseChange is the conductor refusing a request the architect left
// undecided, written as the hub writes the architect's own refusals.
func (a *Architect) refuseChange(ctx context.Context, c store.ContractChange) error {
	if err := a.rec.DecideContractChange(ctx, a.cfg.RunID, c.ID, store.ChangeRefused, undecidedReason, 0); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	shown, err := a.rec.ShowSurface(ctx, a.cfg.RunID, c.Repo, c.Surface)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	body, err := json.Marshal(map[string]any{"request": c.ID, "surface": shown, "from_version": c.FromVersion,
		"reason": undecidedReason, "by_conductor": true})
	if err != nil {
		return fmt.Errorf("encode the refusal: %w", err)
	}
	_, err = a.rec.AppendEvent(ctx, store.Event{RunID: a.cfg.RunID, Kind: hub.EventContractChangeRefused, Subject: c.TicketKey, Body: string(body)})
	return err //nolint:wrapcheck // as above
}

func changeMessage(c store.ContractChange, ru Ruling) string {
	if ru.Decision == RulingAccepted {
		return fmt.Sprintf("Your change request %d on %s was accepted: %s %s v%d is frozen; every consumer is paused with the difference until it acknowledges it.",
			c.ID, c.Surface, ru.Reason, c.Surface, ru.Version)
	}
	return fmt.Sprintf("Your change request %d on %s was refused: %s Keep building against v%d.", c.ID, c.Surface, ru.Reason, c.FromVersion)
}
