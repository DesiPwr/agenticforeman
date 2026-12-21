package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// run44 is a decision as a person answered it: DEV-138 wanted who
// did each step on DEV-137's frozen timeline.
func run44(runID int64) Apply {
	return Apply{
		Decision: store.PersonDecision{ID: 7, RunID: runID, Asker: "architect", Question: "Add who did each step to DEV-137's timeline contract?",
			Tickets: []string{"DEV-137", "DEV-138"}, Hold: []string{"DEV-138"},
			Options: []string{"Add actor fields as contract v3", "Keep v2"}, Recommended: 1, Reason: "DEV-138 needs it",
			State: store.PersonDecisionAnswered, Answer: 1, Note: "name the person or the agent", AnsweredBy: "Naresh"},
		Tickets: []Ticket{
			{Key: "DEV-137", Title: "Ticket timeline API", Description: "## Acceptance criteria\n\n* exactly at, kind, title and detail, and nothing more"},
			{Key: "DEV-138", Title: "Timeline page", Description: "## Acceptance criteria\n\n* shows who did each step"},
		},
		Contracts: []store.ContractVersion{{RunID: runID, Surface: "store.api", Version: 2, Body: "at, kind, title, detail"}},
	}
}

var appliedV3 = Applied{
	Criteria:  []Rewrite{{Ticket: "DEV-137", Criteria: "* exactly at, kind, title, detail and actor"}},
	Contracts: []NextVersion{{Surface: "store.api", Change: "add actor to each step"}},
	Reason:    "the person chose v3",
}

func TestDecideApply(t *testing.T) {
	t.Parallel()
	good := `{"criteria": [{"ticket": "DEV-137", "criteria": "* exactly at, kind, title, detail and actor"}],
		"contracts": [{"surface": "store.api", "change": "add actor to each step"}],
		"reason": "the person chose v3"}`
	tests := []struct {
		name    string
		replies []string
		by      bool
	}{
		{name: "applied", replies: []string{good}},
		{name: "a ticket the decision does not affect is asked again", replies: []string{
			`{"criteria": [{"ticket": "DEV-9", "criteria": "* x"}], "contracts": [], "reason": "r"}`, good}},
		{name: "a contract it was not shown is asked again", replies: []string{
			`{"criteria": [], "contracts": [{"surface": "billing", "change": "x"}], "reason": "r"}`, good}},
		{name: "criteria that are not a list are asked again", by: true, replies: []string{
			`{"criteria": [{"ticket": "DEV-137", "criteria": "prose"}], "contracts": [], "reason": "r"}`, "not sure"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, runID := brokerStore(t)
			rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, tt.replies[turn-1] }}
			got, err := newArchitect(t, st, runID, rt).DecideApply(context.Background(), run44(runID))
			if err != nil {
				t.Fatal(err)
			}
			if len(rt.reqs) != len(tt.replies) {
				t.Fatalf("%d turns, want %d", len(rt.reqs), len(tt.replies))
			}
			want := appliedV3
			if tt.by {
				want = Applied{Reason: undecidedApply, ByConductor: true}
			}
			if !equalApplied(got, want) {
				t.Errorf("applied = %+v, want %+v", got, want)
			}
			assertApplyTurn(t, st, runID, rt.reqs[0].Prompt)
		})
	}
}

// assertApplyTurn checks the turn was shown the answer, the tickets and the
// contracts, and that the ruling was recorded once.
func assertApplyTurn(t *testing.T, st *store.Store, runID int64, prompt string) {
	t.Helper()
	for _, want := range []string{"decision 7", "Add actor fields as contract v3", "Naresh", "name the person or the agent",
		"DEV-137", "nothing more", "store.api v2", "keep every criterion the answer does not change"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt does not name %q:\n%s", want, prompt)
		}
	}
	ds, _ := st.ListDecisions(context.Background(), runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionPerson || !strings.Contains(ds[0].Question, "decision 7") {
		t.Errorf("decisions = %+v, want the apply recorded", ds)
	}
}

func equalApplied(a, b Applied) bool {
	return a.Reason == b.Reason && a.ByConductor == b.ByConductor &&
		slices.Equal(a.Criteria, b.Criteria) && slices.Equal(a.Contracts, b.Contracts) && slices.Equal(a.Park, b.Park) &&
		slices.Equal(a.Order, b.Order)
}

// An answer that holds one ticket until another
// merges is read as an order between them. An order of a ticket the
// decision does not affect, after a ticket neither it nor the answer names,
// or of a ticket after itself is asked again. The architect is told how to
// order two.
func TestDecideApplyOrdersTwoTickets(t *testing.T) {
	t.Parallel()
	order := `{"criteria": [], "contracts": [], "order": [{"ticket": "DEV-138", "after": "DEV-137"}], "reason": "DEV-138 builds on DEV-137"}`
	tests := []struct {
		name  string
		first string
	}{
		{name: "a ticket the decision does not affect is asked again",
			first: `{"criteria": [], "contracts": [], "order": [{"ticket": "DEV-9", "after": "DEV-137"}], "reason": "r"}`},
		{name: "after a ticket nothing names is asked again",
			first: `{"criteria": [], "contracts": [], "order": [{"ticket": "DEV-138", "after": "DEV-9"}], "reason": "r"}`},
		{name: "a ticket after itself is asked again",
			first: `{"criteria": [], "contracts": [], "order": [{"ticket": "DEV-138", "after": "DEV-138"}], "reason": "r"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, runID := brokerStore(t)
			replies := []string{tt.first, order}
			rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, replies[turn-1] }}
			got, err := newArchitect(t, st, runID, rt).DecideApply(context.Background(), run44(runID))
			if err != nil {
				t.Fatal(err)
			}
			if len(rt.reqs) != 2 {
				t.Fatalf("%d turns, want the first reply asked again", len(rt.reqs))
			}
			want := Applied{Order: []Order{{Ticket: "DEV-138", After: "DEV-137"}}, Reason: "DEV-138 builds on DEV-137"}
			if !equalApplied(got, want) {
				t.Errorf("applied = %+v, want %+v", got, want)
			}
			if !strings.Contains(rt.reqs[0].Prompt, `"order"`) {
				t.Errorf("prompt does not say how to order two tickets:\n%s", rt.reqs[0].Prompt)
			}
		})
	}
}

// The ticket to wait for may be one the decision does not affect, when the
// chosen option or the person's note names it as a whole key.
func TestOrderAfterATicketTheAnswerNames(t *testing.T) {
	t.Parallel()
	ap := run44(1)
	ap.Decision.Note = "hold it until DEV-200 merges"
	if err := checkApplied(Applied{Order: []Order{{Ticket: "DEV-138", After: "DEV-200"}}, Reason: "r"}, ap); err != nil {
		t.Errorf("checkApplied = %v, want an order after a ticket the note names allowed", err)
	}
	if err := checkApplied(Applied{Order: []Order{{Ticket: "DEV-138", After: "DEV-20"}}, Reason: "r"}, ap); err == nil {
		t.Error("checkApplied allowed DEV-20, which only a longer key in the note contains")
	}
}

// An answer that parks a held ticket out of the run is
// read as a park; a park of a ticket the decision does not hold is asked
// again. The architect is told how to park one.
func TestDecideApplyParksAHeldTicket(t *testing.T) {
	t.Parallel()
	park := `{"criteria": [], "contracts": [], "park": ["DEV-138"], "reason": "its input does not exist yet"}`
	st, runID := brokerStore(t)
	replies := []string{`{"criteria": [], "contracts": [], "park": ["DEV-137"], "reason": "r"}`, park}
	rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, replies[turn-1] }}
	got, err := newArchitect(t, st, runID, rt).DecideApply(context.Background(), run44(runID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 {
		t.Fatalf("%d turns, want the park of a ticket not held asked again", len(rt.reqs))
	}
	if want := (Applied{Park: []string{"DEV-138"}, Reason: "its input does not exist yet"}); !equalApplied(got, want) {
		t.Errorf("applied = %+v, want %+v", got, want)
	}
	if !strings.Contains(rt.reqs[0].Prompt, "park") {
		t.Errorf("prompt does not say how to park a held ticket:\n%s", rt.reqs[0].Prompt)
	}
}

// An answer that holds a ticket until another
// merges orders it, never parks it. A reply that both parks and orders a
// ticket is asked again, and the architect is told such a ticket only
// goes in order.
func TestDecideApplyNeverParksATicketHeldUntilAnotherMerges(t *testing.T) {
	t.Parallel()
	st, runID := brokerStore(t)
	replies := []string{
		`{"criteria": [], "contracts": [], "park": ["DEV-138"], "order": [{"ticket": "DEV-138", "after": "DEV-137"}], "reason": "r"}`,
		`{"criteria": [], "contracts": [], "order": [{"ticket": "DEV-138", "after": "DEV-137"}], "reason": "it needs DEV-137 merged"}`,
	}
	rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, replies[turn-1] }}
	got, err := newArchitect(t, st, runID, rt).DecideApply(context.Background(), run44(runID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 {
		t.Fatalf("%d turns, want the reply that parks an ordered ticket asked again", len(rt.reqs))
	}
	if len(got.Park) != 0 || !slices.Equal(got.Order, []Order{{Ticket: "DEV-138", After: "DEV-137"}}) {
		t.Errorf("applied = %+v, want DEV-138 ordered after DEV-137 and nothing parked", got)
	}
	if !strings.Contains(rt.reqs[0].Prompt, "never in park") {
		t.Errorf("prompt does not say a ticket held until another merges is never parked:\n%s", rt.reqs[0].Prompt)
	}
}
