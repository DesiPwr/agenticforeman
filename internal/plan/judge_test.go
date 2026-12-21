package plan

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var chargebackMove = RequestToJudge{
	Request: decision.Request{Decision: 7, Ticket: "XY-4073", Summary: "Move the chargeback criterion",
		Criterion: "A chargeback shows on every statement it covers", MoveTo: []string{"XY-4080"}},
	Tickets: []Ticket{
		{Key: "XY-4073", Title: "Chargebacks", Description: "## Acceptance criteria\n\n* A chargeback is recorded\n"},
		{Key: "XY-4080", Title: "Search route", Description: "## Acceptance criteria\n\n* Search finds statements\n"},
	},
}

// The architect reads a ticket request in one fresh turn, given the
// request and the tickets it touches, and its judgement is kept as one
// of the run's decisions. An unusable reply is asked once more; two are
// an error, so the request stays with a person.
func TestJudgeRequest(t *testing.T) {
	t.Parallel()
	good := `{"kind": "move", "changes_requirement": false, "recommended": 1, "reason": "search shows statements, so it belongs there"}`
	for _, tt := range []struct {
		name    string
		replies []string
		turns   int
		ok      bool
	}{
		{"one usable reply", []string{good}, 1, true},
		{"asked again after an unusable reply", []string{`{"kind": "rewrite", "recommended": 1, "reason": "x"}`, good}, 2, true},
		{"two unusable replies", []string{"not sure", "still not sure"}, 2, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			st, runID := brokerStore(t)
			rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, tt.replies[turn-1] }}
			j, err := newArchitect(t, st, runID, rt).JudgeRequest(ctx, chargebackMove)
			if len(rt.reqs) != tt.turns {
				t.Fatalf("%d turns, want %d", len(rt.reqs), tt.turns)
			}
			assertJudgePrompt(t, rt.reqs[0].Prompt)
			if !tt.ok {
				if !errors.Is(err, ErrNoJudgement) {
					t.Fatalf("err = %v, want ErrNoJudgement", err)
				}
				return
			}
			assertJudged(t, st, runID, j, err)
		})
	}
}

// assertJudgePrompt checks the turn is given the request, its tickets
// and the reply's kinds.
func assertJudgePrompt(t *testing.T, prompt string) {
	t.Helper()
	for _, want := range []string{"XY-4073", "XY-4080", "A chargeback shows on every statement it covers", "Search finds statements",
		"changes_requirement", "follow-up", "cleanup", "move"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

// assertJudged checks the judgement read and kept as a run decision.
func assertJudged(t *testing.T, st *store.Store, runID int64, j decision.Judgement, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if j.Kind != decision.JudgedMove || j.ChangesRequirement || j.Recommended != 1 || !strings.Contains(j.Reason, "belongs there") {
		t.Errorf("judgement = %+v", j)
	}
	ds, err := st.ListDecisions(context.Background(), runID)
	if err != nil || len(ds) != 1 || ds[0].Kind != store.DecisionOther || !strings.Contains(ds[0].Answer, "move") {
		t.Errorf("recorded = %+v, %v; want the judgement kept", ds, err)
	}
}
