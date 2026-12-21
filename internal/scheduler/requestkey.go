package scheduler

import (
	"context"
	"fmt"
	"regexp"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ticketKeyIn finds tracker keys, such as PROJ-100, in a person's note.
var ticketKeyIn = regexp.MustCompile(`\b[A-Z][A-Z0-9]*-[0-9]+\b`)

// existingTicket is the ticket a person named when rejecting a request
// because one exists already: the first key in their note other than the
// requester's own; "" when the note names none.
func existingTicket(d store.PersonDecision, r decision.Request) string {
	for _, k := range ticketKeyIn.FindAllString(d.Note, -1) {
		if k != r.Ticket {
			return k
		}
	}
	return ""
}

// citeKey is what a builder is told to cite in place of the request's
// decision number.
func citeKey(d store.PersonDecision, key string) string {
	return fmt.Sprintf("A person answered your ticket request (decision %d) by naming the existing ticket %s: cite %s, not decision %d, "+
		"wherever you refer to it, such as your pull request's description.", d.ID, key, key, d.ID)
}

// tellExistingTicket sends a builder whose follow-up request was rejected
// for an existing ticket that ticket's key, so it cites the key; one not
// building now reads it when it next starts in this run.
func (s *Scheduler) tellExistingTicket(ctx context.Context, d store.PersonDecision, r decision.Request) {
	key := existingTicket(d, r)
	if key == "" || r.Ticket == "" || s.d.Questions == nil {
		return
	}
	m := store.Message{RunID: s.cfg.RunID, From: conductor, To: hub.BuilderName(r.Ticket), Kind: store.KindInfo, Body: citeKey(d, key)}
	if _, err := s.d.Questions.SendMessage(context.WithoutCancel(ctx), m); err != nil {
		s.log.Warn("tell a builder the ticket its request was answered with", "ticket", r.Ticket, "decision", d.ID, "err", err)
	}
}
