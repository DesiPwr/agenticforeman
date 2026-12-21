package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Say sends an agent a message from the operator, which its hooks deliver.
// A message nobody in the run would read is refused, saying why, unless the
// caller asks to queue it.
func (b *backend) Say(ctx context.Context, ref api.RunRef, agent string, o api.SayOptions) (api.Message, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.Message{}, err
	}
	if !o.Queue {
		if err := b.readable(ctx, r, agent); err != nil {
			return api.Message{}, err
		}
	}
	m, err := b.st.SendMessage(ctx, store.Message{RunID: r.ID, From: operator, To: agent, Kind: store.KindInfo, Body: o.Body})
	if err != nil {
		return api.Message{}, err //nolint:wrapcheck // store errors say what failed
	}
	// The message answers the builder's open question, so it leaves the
	// inbox: it would stay there for hours after its answer.
	q, ok, err := b.answered(ctx, m, o.Answers)
	if err != nil {
		return api.Message{}, err
	}
	if ok {
		if err := b.answer(ctx, q, m); err != nil {
			return api.Message{}, err
		}
	}
	return api.Message{ID: m.ID, From: m.From, To: m.To, Body: m.Body, Sent: m.CreatedAt}, nil
}

// readable returns an error wrapping api.ErrConflict when the agent has no
// turn running or to come in run r, so would never read a message.
func (b *backend) readable(ctx context.Context, r store.Run, agent string) error {
	refuse := func(why string) error {
		return fmt.Errorf("not sent to %s: %s; queue it to store it anyway: %w", agent, why, api.ErrConflict)
	}
	role, key, onTicket := ticketAgent(agent)
	if !onTicket {
		if !runLive(r) {
			return refuse(fmt.Sprintf("%s is not running; run %d is %s", agent, r.ID, r.State))
		}
		return nil
	}
	if role != hub.RoleBuilder {
		return refuse(fmt.Sprintf("%s has no inbox; message %s instead", roleName(role), hub.BuilderName(key)))
	}
	t, err := b.st.GetTicket(ctx, r.ID, key)
	if err != nil {
		return apiErr(err)
	}
	if rc, pending := builderReach(r, t); !pending {
		return refuse(rc.Reason)
	}
	return nil
}

// ticketAgent splits a ticket agent's name, such as builder-DEV-1, into its
// role and ticket. Other agents, such as the architect, are on no ticket.
func ticketAgent(name string) (role, key string, ok bool) {
	role, key, ok = strings.Cut(name, "-")
	switch {
	case !ok || key == "":
		return "", "", false
	case role == hub.RoleBuilder, role == hub.RoleQA, role == hub.RoleReviewer:
		return role, key, true
	}
	return "", "", false
}

func roleName(role string) string {
	if role == hub.RoleQA {
		return "QA"
	}
	return "the " + role
}

// runLive reports whether agents may still run in r: it is building, or its
// plan waits to be approved.
func runLive(r store.Run) bool { return r.State == store.RunRunning || r.State == store.RunPlanned }

// builderReach says whether t's builder has a turn running or to come in
// run r, and when it has neither, why not. A queued ticket's builder has not
// started, so the page offers no message, but one sent is read when it does.
func builderReach(r store.Run, t store.Ticket) (rc api.Reach, pending bool) {
	rc.To = hub.BuilderName(t.Key)
	switch {
	case !runLive(r):
		rc.Reason = fmt.Sprintf("the builder is not running; run %d is %s", r.ID, r.State)
	case t.State == scheduler.StateBuilding:
		return rc, true
	case t.State == scheduler.StateQueued:
		rc.Reason = "the builder has not started; the ticket is queued"
		return rc, true
	default:
		rc.Reason = "the builder is not running; " + notBuilding(t.State)
	}
	return rc, false
}

// notBuilding says what a ticket that nobody works on waits for.
func notBuilding(state string) string {
	switch state {
	case scheduler.StateHeld:
		return "the ticket is held"
	case scheduler.StateStalled:
		return "the ticket stalled"
	case scheduler.StateReview:
		return "its pull request is open and waits for a person"
	case scheduler.StateClosed:
		return "its pull request was closed"
	case scheduler.StateInterrupted:
		return "the ticket was interrupted"
	case scheduler.StateResumed:
		return "the ticket waits for the next run"
	}
	return "the ticket is " + state
}

// ticketReach is who a message about t reaches in run r. While someone
// works on it, the role at work is the one whose session started last.
func (b *backend) ticketReach(ctx context.Context, r store.Run, t store.Ticket) (api.Reach, error) {
	rc, _ := builderReach(r, t)
	if rc.Reason != "" {
		return rc, nil
	}
	ss, err := b.st.TicketSessions(ctx, r.ID, t.Key)
	if err != nil {
		return api.Reach{}, err //nolint:wrapcheck // store errors say what failed
	}
	rc.Working = hub.RoleBuilder
	if len(ss) > 0 {
		rc.Working = ss[len(ss)-1].Role
	}
	return rc, nil
}
