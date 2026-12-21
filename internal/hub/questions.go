package hub

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Events of a builder's question to the architect, each about its ticket.
// The body is a QuestionBody. The conductor reads them to put the question
// to the architect and to raise it once it waits too long; the ticket page
// shows them in its timeline.
const (
	EventBuilderQuestion  = "builder_question"  // a builder sent the architect a question or blocking message
	EventQuestionAnswered = "question_answered" // the architect answered it
	EventQuestionPassed   = "question_passed"   // the architect put it to a person with ask_person
	EventQuestionRaised   = "question_raised"   // nobody answered it in time, so afm raised it to the person
)

// QuestionEventKinds are every question event kind.
var QuestionEventKinds = []string{EventBuilderQuestion, EventQuestionAnswered, EventQuestionPassed, EventQuestionRaised}

// Operator is the name a person goes by in a run's messages: what is sent
// to it shows in the inbox.
const Operator = "operator"

// QuestionBody is a question event's body. Message is the builder's
// message; Answer is the architect's answer, or why it was passed or
// raised; DecisionID is the person decision it was passed to.
type QuestionBody struct {
	Agent      string `json:"agent"`
	Ticket     string `json:"ticket"`
	Message    int64  `json:"message"`
	Kind       string `json:"kind,omitempty"`
	Question   string `json:"question,omitempty"`
	Answer     string `json:"answer,omitempty"`
	DecisionID int64  `json:"decision_id,omitempty"`
}

// recordQuestion records a builder's question or blocking message to the
// architect, so the conductor sees it waits for an answer.
func (s *Server) recordQuestion(ctx context.Context, m store.Message) error {
	if s.id.Role != RoleBuilder || m.To != RoleArchitect || m.Kind == store.KindInfo {
		return nil
	}
	return s.appendEvent(ctx, EventBuilderQuestion, s.id.Ticket,
		QuestionBody{Agent: s.id.Agent, Ticket: s.id.Ticket, Message: m.ID, Kind: m.Kind, Question: m.Body})
}
