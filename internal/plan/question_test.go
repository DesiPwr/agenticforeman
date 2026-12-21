package plan

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// askArchitect stores a builder's blocking question to the architect, as
// the hub's send tool does, and returns it as the conductor puts it.
func askArchitect(t *testing.T, st *store.Store, runID int64) BuilderQuestion {
	t.Helper()
	m, err := st.SendMessage(context.Background(), store.Message{RunID: runID, From: hub.BuilderName("DEV-50"), To: hub.RoleArchitect,
		Kind: store.KindBlocking, Body: "Should status show refused contracts too?"})
	if err != nil {
		t.Fatal(err)
	}
	return BuilderQuestion{Message: m, Ticket: Ticket{Key: "DEV-50", Title: "Status shows frozen contracts", Description: "Needs the frozen version."}}
}

// toldBuilder reports whether the architect sent DEV-50's builder a
// message saying want.
func toldBuilder(t *testing.T, st *store.Store, runID int64, want string) bool {
	t.Helper()
	msgs, err := st.ListMessages(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(msgs, func(m store.Message) bool {
		return m.From == hub.RoleArchitect && m.To == hub.BuilderName("DEV-50") && strings.Contains(m.Body, want)
	})
}

func TestAnswerQuestion(t *testing.T) {
	t.Parallel()
	answer := `{"to":"builder-DEV-50","body":"No: show frozen ones only, as the criteria say."}`
	tests := []struct {
		name   string
		act    func(turn int) ([][2]string, string)
		want   string
		by     bool
		turns  int
		reason string
	}{
		{name: "an answer sent to the builder", want: RulingAnswered, turns: 1, reason: "show frozen ones only",
			act: func(int) ([][2]string, string) {
				return [][2]string{{"send", answer}}, "Reason: the criteria say so."
			}},
		{name: "passed to the person through ask_person", want: RulingPassed, turns: 1, reason: "passed to the person as decision",
			act: func(int) ([][2]string, string) {
				ask := `{"question":"Should DEV-50 show refused contracts?","tickets":["DEV-50"],"options":["yes","no"],"recommended":2,"reason":"the criteria say frozen"}`
				return [][2]string{{"ask_person", ask}}, "Reason: only a person can widen the criteria."
			}},
		{name: "a question about another ticket does not pass it", want: RulingRaised, by: true, turns: 2, reason: "did not answer",
			act: func(int) ([][2]string, string) {
				ask := `{"question":"Other?","tickets":["DEV-48"],"options":["yes","no"],"recommended":1,"reason":"r"}`
				return [][2]string{{"ask_person", ask}}, "Reason: asked."
			}},
		{name: "two turns that answer nothing raise it", want: RulingRaised, by: true, turns: 2, reason: "did not answer",
			act: func(int) ([][2]string, string) { return nil, "I am not sure." }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			st, runID := brokerStore(t)
			q := askArchitect(t, st, runID)
			rt := &hubRunner{st: st, run: runID, act: tt.act}
			ru, err := newArchitect(t, st, runID, rt).AnswerQuestion(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if ru.Decision != tt.want || ru.ByConductor != tt.by || !strings.Contains(ru.Reason, tt.reason) {
				t.Errorf("ruling = %+v, want %s (by conductor %v) with reason %q", ru, tt.want, tt.by, tt.reason)
			}
			if len(rt.reqs) != tt.turns {
				t.Fatalf("%d turns, want %d", len(rt.reqs), tt.turns)
			}
			assertQuestionTurn(t, rt.reqs[0], q)
			assertQuestionRecords(t, st, runID, ru)
		})
	}
}

// assertQuestionRecords checks the one question decision recorded, and that
// a passed question names its person decision and the builder was told.
func assertQuestionRecords(t *testing.T, st *store.Store, runID int64, ru Ruling) {
	t.Helper()
	if ru.Decision == RulingPassed && (ru.PersonDecision == 0 || !toldBuilder(t, st, runID, "passed to the person")) {
		t.Errorf("a passed question names no person decision, or the builder was not told: %+v", ru)
	}
	ds, _ := st.ListDecisions(context.Background(), runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionQuestion || !strings.HasPrefix(ds[0].Answer, ru.Decision) {
		t.Errorf("decisions = %+v, want one %s question decision", ds, ru.Decision)
	}
}

// Two questions queued from one builder: the answer to the first is not the
// answer to the second, so a second turn that sends nothing raises it.
func TestAnswerToOneQuestionDoesNotAnswerTheNext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	first, second := askArchitect(t, st, runID), askArchitect(t, st, runID)
	answer := `{"to":"builder-DEV-50","body":"No: show frozen ones only."}`
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) { return [][2]string{{"send", answer}}, "Reason: the criteria." }}
	a := newArchitect(t, st, runID, rt)
	if ru, err := a.AnswerQuestion(ctx, first); err != nil || ru.Decision != RulingAnswered {
		t.Fatalf("first = %+v, %v; want answered", ru, err)
	}
	rt.act = func(int) ([][2]string, string) { return nil, "I am not sure." }
	ru, err := a.AnswerQuestion(ctx, second)
	if err != nil || ru.Decision != RulingRaised {
		t.Errorf("second = %+v, %v; want raised, as nothing answered it", ru, err)
	}
}

// assertQuestionTurn checks a question's turn is the architect's with the
// hub's tools, told the question, its ticket and how to settle it.
func assertQuestionTurn(t *testing.T, req runtime.Request, q BuilderQuestion) {
	t.Helper()
	for _, want := range []string{"builder-DEV-50", q.Message.Body, "DEV-50: Status shows frozen contracts", "send", "ask_person", fmt.Sprint(q.Message.ID)} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	if req.Agent.Name != hub.RoleArchitect {
		t.Errorf("turn agent = %+v, want the architect with the hub's tools", req.Agent)
	}
}
