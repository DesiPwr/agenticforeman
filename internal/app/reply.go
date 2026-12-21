package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventOperatorAnswered is written when the operator answers an agent's
// question to them, by afm reply, the feed's Reply or a message to the
// builder that asked. Its subject is the asker's ticket, or the asker when
// it works on none.
const EventOperatorAnswered = "operator_answered"

// operatorAnswer is the body of an EventOperatorAnswered event.
type operatorAnswer struct {
	Ticket     string `json:"ticket,omitempty"`
	Agent      string `json:"agent"`
	QuestionID int64  `json:"question_id"`
	Question   string `json:"question"`
	MessageID  int64  `json:"message_id"`
	Answer     string `json:"answer"`
}

// Reply sends text to the agent who wrote message id to the operator in
// run ref, as afm say does, and answers that message, so it leaves the
// inbox.
func (b *backend) Reply(ctx context.Context, ref api.RunRef, id int64, o api.SayOptions) (api.Message, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.Message{}, err
	}
	q, err := b.operatorMessage(ctx, r.ID, id)
	if err != nil {
		return api.Message{}, err
	}
	if q.To != operator {
		return api.Message{}, fmt.Errorf("message %d of run %d is to %s, not you: %w", id, r.ID, q.To, api.ErrNotFound)
	}
	o.Answers = q.ID
	return b.Say(ctx, api.RunRef(r.ID), q.From, o)
}

// answered is the message to the operator that m, sent to an agent, answers:
// the one it names, or else the oldest unread question its builder asked in
// the run. False when it answers none.
func (b *backend) answered(ctx context.Context, m store.Message, answers int64) (store.Message, bool, error) {
	if answers != 0 {
		q, err := b.operatorMessage(ctx, m.RunID, answers)
		return q, err == nil, err
	}
	if role, _, ok := ticketAgent(m.To); !ok || role != hub.RoleBuilder {
		return store.Message{}, false, nil
	}
	open, err := b.st.Inbox(ctx, m.RunID, operator)
	if err != nil {
		return store.Message{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	i := slices.IndexFunc(open, func(q store.Message) bool { return q.From == m.To && q.Kind == store.KindQuestion })
	if i < 0 {
		return store.Message{}, false, nil
	}
	return open[i], true, nil
}

// answer marks q read, as m answers it, and records a question's answer
// for the asker's timeline.
func (b *backend) answer(ctx context.Context, q, m store.Message) error {
	if err := b.st.MarkRead(ctx, q.RunID, q.ID); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	if q.Kind != store.KindQuestion {
		return nil
	}
	key, _ := strings.CutPrefix(q.From, hub.RoleBuilder+"-")
	body, err := json.Marshal(operatorAnswer{Ticket: key, Agent: q.From, QuestionID: q.ID, Question: q.Body, MessageID: m.ID, Answer: m.Body})
	if err != nil {
		return fmt.Errorf("record the answer to message %d: %w", q.ID, err)
	}
	if _, err := b.st.AppendEvent(ctx, store.Event{RunID: q.RunID, Kind: EventOperatorAnswered, Subject: key, Body: string(body)}); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	return nil
}

// replyHint is how to answer message id of run from the command line.
func replyHint(run, id int64) string {
	return fmt.Sprintf(`afm reply --run %d %d "<text>"`, run, id)
}
