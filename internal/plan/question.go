package plan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How a builder's question to the architect was settled.
const (
	RulingAnswered = "answered" // the architect sent the builder an answer or a decision
	RulingPassed   = "passed"   // the architect put it to a person with ask_person
	RulingRaised   = "raised"   // nobody answered it, so afm raises it to the person
)

// BuilderQuestion is a question or blocking message a builder sent the
// architect, and its ticket.
type BuilderQuestion struct {
	Message store.Message
	Ticket  Ticket
}

const unansweredQuestion = "the architect did not answer in two turns, so afm raises it to the person"

// AnswerQuestion has the architect answer a builder's question, in fresh
// turns through the hub's tools: by sending the builder an answer or a
// decision, or by passing it to a person with an ask_person question naming
// the ticket. A question two turns leave unanswered is raised: the
// conductor puts it to the person and tells the builder.
func (a *Architect) AnswerQuestion(ctx context.Context, q BuilderQuestion) (Ruling, error) {
	m, key := q.Message, q.Ticket.Key
	builder := hub.BuilderName(key)
	question := fmt.Sprintf("Answer %s's question (message %d)?", builder, m.ID)
	body := fmt.Sprintf("%s\n\nTicket %s: %s\n%s\n\nThe %s message %s sent you:\n%s\n",
		question, key, q.Ticket.Title, q.Ticket.Description, m.Kind, builder, m.Body)
	reply := fmt.Sprintf(`Settle it in this turn, with the hub's tools:
- If the requirements, the plan or past decisions answer it, or it is yours to decide, call send(to %q, kind "info", body) with your answer or decision and what the builder should do now.
- If only a person can settle it, such as a requirements conflict, call ask_person with %s in tickets (and in hold if the builder must wait), then send(to %q) saying it was passed to the person.
Then call ack(message %d), and end your reply with one line: Reason: <one or two sentences>.`, builder, key, builder, m.ID)
	before, err := a.marksOn(ctx, key)
	if err != nil {
		return Ruling{}, err
	}
	before.message = max(before.message, m.ID)
	ru, err := a.broker(ctx, ask{kind: store.DecisionQuestion, question: question, body: body, reply: reply, tickets: []string{key}}, "",
		func(ctx context.Context, text string) (Ruling, bool, error) {
			return a.questionRuling(ctx, q, before, text)
		},
		func(context.Context) (Ruling, error) {
			return Ruling{Decision: RulingRaised, Reason: unansweredQuestion, ByConductor: true}, nil
		})
	if err != nil || ru.Decision != RulingPassed {
		return ru, err
	}
	// Said in code, so the builder hears it was passed whatever the turn sent.
	return ru, a.tell(ctx, builder, fmt.Sprintf("Your question (message %d) was passed to the person as decision %d. "+
		"afm sends you the answer when they give it.", m.ID, ru.PersonDecision))
}

// marks are the newest person decision the architect filed on a ticket and
// the newest message it sent the ticket's builder, taken before a question's
// turns: only what comes after them settles that question, so the answer to
// one question never counts for the next one the builder queued.
type marks struct {
	decision, message int64
}

func (a *Architect) marksOn(ctx context.Context, key string) (marks, error) {
	d, err := a.lastDecisionOn(ctx, key)
	if err != nil {
		return marks{}, err
	}
	msgs, err := a.toBuilder(ctx, key)
	if err != nil {
		return marks{}, err
	}
	var m int64
	if len(msgs) > 0 {
		m = msgs[len(msgs)-1].ID
	}
	return marks{decision: d, message: m}, nil
}

// questionRuling reads what the architect's turn did: a person decision on
// the ticket filed since before passes it, and a message to the builder
// sent since before answers it.
func (a *Architect) questionRuling(ctx context.Context, q BuilderQuestion, before marks, text string) (Ruling, bool, error) {
	key := q.Ticket.Key
	last, err := a.lastDecisionOn(ctx, key)
	if err != nil {
		return Ruling{}, false, err
	}
	if last > before.decision {
		return Ruling{Decision: RulingPassed, PersonDecision: last,
			Reason: fmt.Sprintf("passed to the person as decision %d: %s", last, replyReason(text))}, true, nil
	}
	msgs, err := a.toBuilder(ctx, key)
	if err != nil {
		return Ruling{}, false, err
	}
	i := slices.IndexFunc(msgs, func(m store.Message) bool { return m.ID > before.message })
	if i < 0 {
		return Ruling{}, false, nil
	}
	return Ruling{Decision: RulingAnswered, Reason: strings.TrimSpace(msgs[i].Body)}, true, nil
}

// toBuilder are the messages the architect sent the ticket's builder in
// this run, oldest first.
func (a *Architect) toBuilder(ctx context.Context, key string) ([]store.Message, error) {
	msgs, err := a.rec.ListMessages(ctx, a.cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("read the architect's messages: %w", err)
	}
	builder := hub.BuilderName(key)
	return slices.DeleteFunc(msgs, func(m store.Message) bool { return m.From != hub.RoleArchitect || m.To != builder }), nil
}

// lastDecisionOn is the newest person decision the architect filed that
// names the ticket, or 0 when it filed none.
func (a *Architect) lastDecisionOn(ctx context.Context, key string) (int64, error) {
	ds, err := a.rec.TicketPersonDecisions(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("read %s's person decisions: %w", key, err)
	}
	var last int64
	for _, d := range ds {
		if d.RunID == a.cfg.RunID && d.Asker == hub.RoleArchitect {
			last = max(last, d.ID)
		}
	}
	return last, nil
}
