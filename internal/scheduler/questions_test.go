package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const blockingQuestion = "Should status show refused contracts too?"

// AnswerQuestion settles a builder's question as f.question says, writing
// what the architect's hub tools would to the real store: an answer sent to
// the builder, or a person decision naming the ticket.
func (f *fakeArchitect) AnswerQuestion(ctx context.Context, q plan.BuilderQuestion) (plan.Ruling, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.questions = append(f.questions, q)
	switch f.question {
	case plan.RulingAnswered:
		body := "No: show frozen ones only."
		_, err := f.st.SendMessage(ctx, store.Message{RunID: f.run, From: hub.RoleArchitect, To: hub.BuilderName(q.Ticket.Key), Kind: store.KindInfo, Body: body})
		return plan.Ruling{Decision: plan.RulingAnswered, Reason: body}, err
	case plan.RulingPassed:
		d, err := f.st.FilePersonDecision(ctx, store.PersonDecision{RunID: f.run, Asker: hub.RoleArchitect, Question: "Show refused contracts?",
			Tickets: []string{q.Ticket.Key}, Options: []string{"yes", "no"}, Recommended: 2, Reason: "the criteria say frozen"})
		return plan.Ruling{Decision: plan.RulingPassed, PersonDecision: d.ID, Reason: "passed to the person"}, err
	}
	return plan.Ruling{Decision: plan.RulingRaised, Reason: "the architect did not answer in two turns", ByConductor: true}, nil
}

// askOnStart makes DEV-1's builder send the architect a blocking question
// as it starts, through the hub's send tool.
func (r *rig) askOnStart(t *testing.T) {
	t.Helper()
	r.builder.onStart = func(key string) {
		srv, err := hub.New(r.store, hub.Identity{RunID: r.runID, Role: hub.RoleBuilder, Agent: hub.BuilderName(key), Ticket: key})
		if err != nil {
			t.Error(err)
			return
		}
		args, _ := json.Marshal(map[string]string{"to": hub.RoleArchitect, "kind": store.KindBlocking, "body": blockingQuestion})
		if res := srv.Call(context.Background(), "send", args); res.IsError {
			t.Errorf("send: %s", res.Text())
		}
	}
}

// questionEvents are the run's question events, by kind.
func (r *rig) questionEvents(t *testing.T) map[string][]hub.QuestionBody {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, hub.QuestionEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]hub.QuestionBody{}
	for _, e := range evs {
		var b hub.QuestionBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		if e.Subject != "DEV-1" || b.Ticket != "DEV-1" {
			t.Errorf("event %s is about %q (body %q), want DEV-1", e.Kind, e.Subject, b.Ticket)
		}
		out[e.Kind] = append(out[e.Kind], b)
	}
	return out
}

// messagesTo are the run's messages to one recipient.
func (r *rig) messagesTo(t *testing.T, to string) []store.Message {
	t.Helper()
	all, err := r.store.ListMessages(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(m store.Message) bool { return m.To != to })
}

func runQuestion(t *testing.T, r *rig, s *Scheduler) {
	t.Helper()
	r.askOnStart(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	if err := s.Run(ctx); err != nil {
		t.Fatalf("Run, given %s to settle the question: %v", waitLimit, err)
	}
}

func TestABlockingQuestionGetsTheArchitectsReply(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		ruling  string
		settled string
		raised  bool
	}{
		{name: "answered", ruling: plan.RulingAnswered, settled: hub.EventQuestionAnswered},
		{name: "passed to the person as an inbox question", ruling: plan.RulingPassed, settled: hub.EventQuestionPassed},
		{name: "one the architect cannot settle is raised", ruling: plan.RulingRaised, settled: hub.EventQuestionRaised, raised: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			a := &fakeArchitect{question: tt.ruling}
			s := r.brokered(t, 1, a)
			runQuestion(t, r, s)
			if len(a.questions) != 1 || a.questions[0].Ticket.Key != "DEV-1" || a.questions[0].Message.Body != blockingQuestion {
				t.Fatalf("architect was asked %+v, want DEV-1's question once", a.questions)
			}
			evs := r.questionEvents(t)
			if len(evs[hub.EventBuilderQuestion]) != 1 || len(evs[tt.settled]) != 1 || evs[tt.settled][0].Message != a.questions[0].Message.ID {
				t.Fatalf("question events = %+v, want the question and one %s for it", evs, tt.settled)
			}
			if tt.ruling == plan.RulingPassed && evs[tt.settled][0].DecisionID == 0 {
				t.Errorf("passed event names no decision: %+v", evs[tt.settled][0])
			}
			assertRaised(t, r, tt.raised)
			assertQuestionRead(t, r)
		})
	}
}

func TestAnUnansweredQuestionPastTheLimitIsRaised(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.questionWait = time.Nanosecond
	s := r.scheduler(t, 1) // no architect runs, so nobody answers
	runQuestion(t, r, s)
	evs := r.questionEvents(t)
	if len(evs[hub.EventQuestionRaised]) != 1 || !strings.Contains(evs[hub.EventQuestionRaised][0].Answer, "no answer") {
		t.Fatalf("question events = %+v, want the question raised once for having no answer", evs)
	}
	assertRaised(t, r, true)
	assertQuestionRead(t, r)
}

func TestAQuestionWithinTheLimitIsNotRaised(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1) // the default limit is minutes
	runQuestion(t, r, s)
	if evs := r.questionEvents(t); len(evs[hub.EventQuestionRaised]) != 0 {
		t.Fatalf("question events = %+v, want none raised within the limit", evs)
	}
	assertRaised(t, r, false)
}

// assertRaised checks the person has the question in the inbox, with the
// ticket and the question, and the builder was told, exactly when raised.
func assertRaised(t *testing.T, r *rig, raised bool) {
	t.Helper()
	inbox := r.messagesTo(t, hub.Operator)
	told := slices.ContainsFunc(r.messagesTo(t, hub.BuilderName("DEV-1")), func(m store.Message) bool {
		return strings.Contains(m.Body, "raised it to the person")
	})
	if !raised {
		if len(inbox) != 0 || told {
			t.Errorf("inbox = %+v, builder told %v; want nothing raised", inbox, told)
		}
		return
	}
	if len(inbox) != 1 || inbox[0].Kind != store.KindQuestion || inbox[0].From != hub.BuilderName("DEV-1") ||
		!strings.Contains(inbox[0].Body, "DEV-1") || !strings.Contains(inbox[0].Body, blockingQuestion) {
		t.Errorf("inbox = %+v, want one question from DEV-1's builder naming the ticket and the question", inbox)
	}
	if !told {
		t.Errorf("builder messages = %+v, want it told the question was raised", r.messagesTo(t, hub.BuilderName("DEV-1")))
	}
}

// assertQuestionRead checks the builder's message is marked read once
// settled, so a blocking one no longer holds the architect's turns.
func assertQuestionRead(t *testing.T, r *rig) {
	t.Helper()
	open, err := r.store.Inbox(context.Background(), r.runID, hub.RoleArchitect)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Errorf("architect's unread = %+v, want the settled question read", open)
	}
}
