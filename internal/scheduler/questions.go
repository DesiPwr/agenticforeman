package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// defaultQuestionWait is how long a builder's question waits for the
// architect before afm raises it to the person.
const defaultQuestionWait = 5 * time.Minute

// conductor is who afm's own messages to agents come from.
const conductor = "afm"

// Questions are the records of builders' questions to the architect: the
// hub's question events, and the messages that raise one to the person and
// tell its builder. *store.Store is one.
type Questions interface {
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	SendMessage(ctx context.Context, m store.Message) (store.Message, error)
	MarkRead(ctx context.Context, runID, id int64) error
}

// openQuestion is a builder's question nobody has settled yet, and when it
// was asked.
type openQuestion struct {
	hub.QuestionBody
	asked time.Time
}

// openQuestions are the run's builder questions to the architect with no
// answer, no person decision and not raised, oldest first.
func (s *Scheduler) openQuestions(ctx context.Context) ([]openQuestion, error) {
	if s.d.Questions == nil {
		return nil, nil
	}
	evs, err := s.d.Questions.ListKindEvents(ctx, s.cfg.RunID, hub.QuestionEventKinds...)
	if err != nil {
		return nil, fmt.Errorf("read builders' questions: %w", err)
	}
	settled := map[int64]bool{}
	var asked []openQuestion
	for _, e := range evs {
		var b hub.QuestionBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil || b.Message == 0 {
			continue
		}
		if e.Kind != hub.EventBuilderQuestion {
			settled[b.Message] = true
			continue
		}
		asked = append(asked, openQuestion{QuestionBody: b, asked: e.CreatedAt})
	}
	var open []openQuestion
	for _, q := range asked {
		if !settled[q.Message] {
			open = append(open, q)
		}
	}
	return open, nil
}

// raiseLate raises every open question that waited past the limit, whether
// or not the architect is deciding it: a builder never waits longer.
func (s *Scheduler) raiseLate(ctx context.Context) {
	open, err := s.openQuestions(ctx)
	if err != nil {
		s.log.Warn("read builders' questions", "err", err)
		return
	}
	wait := s.questionWait()
	for _, q := range open {
		if s.cfg.Clock().Sub(q.asked) >= wait {
			s.raise(ctx, q.QuestionBody, fmt.Sprintf("had no answer from the architect in %s", wait))
		}
	}
}

func (s *Scheduler) questionWait() time.Duration {
	if s.cfg.QuestionWait > 0 {
		return s.cfg.QuestionWait
	}
	return defaultQuestionWait
}

// nextQuestion is the oldest open builder question not yet put to the
// architect this run.
func (s *Scheduler) nextQuestion(ctx context.Context, l *loop) (request, bool, error) {
	open, err := s.openQuestions(ctx)
	if err != nil {
		return request{}, false, err
	}
	for _, q := range open {
		key := fmt.Sprintf("question %d", q.Message)
		if l.tried[key] {
			continue
		}
		bq := plan.BuilderQuestion{Ticket: planTicket(l, q.Ticket),
			Message: store.Message{ID: q.Message, RunID: s.cfg.RunID, From: q.Agent, To: hub.RoleArchitect, Kind: q.Kind, Body: q.Question, CreatedAt: q.asked}}
		return request{key: key, what: fmt.Sprintf("%s asks the architect (message %d)", q.Ticket, q.Message),
			decide: func(ctx context.Context) (plan.Ruling, error) { return s.d.Architect.AnswerQuestion(ctx, bq) },
			after:  func(ctx context.Context, _ *loop, r ruled) { s.questionRuled(ctx, q.QuestionBody, r) }}, true, nil
	}
	return request{}, false, nil
}

// questionRuled records how the architect settled a question. One it left
// unsettled, or could not take, is raised to the person.
func (s *Scheduler) questionRuled(ctx context.Context, q hub.QuestionBody, r ruled) {
	ru := r.ruled
	switch {
	case r.err != nil:
		s.raise(ctx, q, "the architect could not answer it: "+r.err.Error())
	case ru.Decision == plan.RulingAnswered:
		q.Answer = ru.Reason
		s.settle(ctx, hub.EventQuestionAnswered, q)
	case ru.Decision == plan.RulingPassed:
		q.Answer, q.DecisionID = ru.Reason, ru.PersonDecision
		s.settle(ctx, hub.EventQuestionPassed, q)
	default:
		s.raise(ctx, q, "was not answered: "+ru.Reason)
	}
}

// raise puts a question to the person in the inbox, as a question from its
// builder naming the ticket, and tells the builder, unless it is already
// raised.
func (s *Scheduler) raise(ctx context.Context, q hub.QuestionBody, why string) {
	ctx = context.WithoutCancel(ctx)
	if s.raised(ctx, q.Message) {
		return
	}
	ask := fmt.Sprintf("%s asked the architect (message %d) and it %s, so afm raises it to you. The question: %s",
		q.Ticket, q.Message, why, q.Question)
	tell := fmt.Sprintf("Your question to the architect (message %d) %s, so afm raised it to the person in their inbox. "+
		"Their answer comes to you as a message. Carry on with what does not depend on it.", q.Message, why)
	for _, m := range []store.Message{
		{RunID: s.cfg.RunID, From: q.Agent, To: hub.Operator, Kind: store.KindQuestion, Body: ask},
		{RunID: s.cfg.RunID, From: conductor, To: q.Agent, Kind: store.KindInfo, Body: tell},
	} {
		if _, err := s.d.Questions.SendMessage(ctx, m); err != nil {
			s.log.Warn("raise a builder's question", "ticket", q.Ticket, "message", q.Message, "err", err)
			return
		}
	}
	q.Answer = why
	s.settle(ctx, hub.EventQuestionRaised, q)
	s.log.Warn("builder's question raised to the person", "ticket", q.Ticket, "message", q.Message, "why", why)
}

// raised reports whether the question was raised already; a record that
// cannot be read counts as not, as raising twice beats never.
func (s *Scheduler) raised(ctx context.Context, id int64) bool {
	evs, err := s.d.Questions.ListKindEvents(ctx, s.cfg.RunID, hub.EventQuestionRaised)
	if err != nil {
		return false
	}
	for _, e := range evs {
		var b hub.QuestionBody
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Message == id {
			return true
		}
	}
	return false
}

// settle records how a question was settled, and marks the builder's
// message read, so a blocking one no longer holds the architect's turns.
func (s *Scheduler) settle(ctx context.Context, kind string, q hub.QuestionBody) {
	ctx = context.WithoutCancel(ctx)
	q.Kind, q.Question = "", ""
	body, err := json.Marshal(q)
	if err == nil {
		_, err = s.d.Questions.AppendEvent(ctx, store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: q.Ticket, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record a builder's question", "kind", kind, "ticket", q.Ticket, "err", err)
	}
	if err := s.d.Questions.MarkRead(ctx, s.cfg.RunID, q.Message); err != nil {
		s.log.Warn("mark a builder's question read", "message", q.Message, "err", err)
	}
}
