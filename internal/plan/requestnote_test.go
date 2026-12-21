package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// decision3 is a decision as the operator answered it.
func decision3() RequestNote {
	return RequestNote{
		Decision: store.PersonDecision{ID: 3, Question: "Apply XY-4773's ticket request?", Options: []string{"Apply it", "Reject it", "Ask"},
			Answer: 1, AnsweredBy: "Naresh", Note: "move only the offered neither half and 7.s9; XY-4773 keeps the 403 half"},
		Source: "XY-4773", Criterion: "X is refused (403) and offered neither (allowed_actions).", MoveTo: []string{"XY-4767"},
		Clauses: []string{"gap@v1.2#7.s9"}, Carried: []string{"gap@v1.2#7.s8", "gap@v1.2#7.s9"},
		Tickets: []Ticket{
			{Key: "XY-4773", Title: "Edits", Description: "## Acceptance criteria\n\n* X is refused (403) and offered neither (allowed_actions)."},
			{Key: "XY-4767", Title: "Actions", Description: "## Acceptance criteria\n\n* Rows list actions"},
		},
	}
}

func TestApplyRequestNote(t *testing.T) {
	t.Parallel()
	good := `{"edits": [{"ticket": "XY-4767", "add": ["X is offered neither (allowed_actions)."], "add_clauses": ["gap@v1.2#7.s9"]},
		{"ticket": "XY-4773", "remove": ["X is refused (403) and offered neither (allowed_actions)."], "add": ["X is refused (403)."], "remove_clauses": ["gap@v1.2#7.s9"]}],
		"reason": "the note splits it"}`
	tests := []struct {
		name    string
		replies []string
		edits   int
		cannot  string
	}{
		{name: "edits", replies: []string{good}, edits: 2},
		{name: "cannot", replies: []string{`{"cannot": "the note names 7.s12, which XY-4773 does not carry", "reason": "r"}`}, cannot: "7.s12"},
		{name: "a ticket outside the request is asked again", replies: []string{
			`{"edits": [{"ticket": "XY-1", "add": ["x"]}], "reason": "r"}`, good}, edits: 2},
		{name: "a clause the source lacks is asked again", replies: []string{
			`{"edits": [{"ticket": "XY-4767", "add_clauses": ["gap@v1.2#7.s1"]}], "reason": "r"}`, good}, edits: 2},
		{name: "two unusable replies put it back", replies: []string{"no idea", "still none"}, cannot: "two turns"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, runID := brokerStore(t)
			rt := &hubRunner{st: st, run: runID, act: func(turn int) ([][2]string, string) { return nil, tt.replies[turn-1] }}
			got, err := newArchitect(t, st, runID, rt).ApplyRequestNote(context.Background(), decision3())
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Edits) != tt.edits || !strings.Contains(got.Cannot, tt.cannot) || (tt.cannot == "") != (got.Cannot == "") {
				t.Errorf("edits = %+v, want %d edits and cannot containing %q", got, tt.edits, tt.cannot)
			}
			for _, want := range []string{"XY-4773", "XY-4767", "keeps the 403 half", "gap@v1.2#7.s8", "X is refused (403) and offered neither"} {
				if !strings.Contains(rt.reqs[0].Prompt, want) {
					t.Errorf("prompt does not name %q:\n%s", want, rt.reqs[0].Prompt)
				}
			}
		})
	}
}

func TestCheckRequestEdits(t *testing.T) {
	t.Parallel()
	n := decision3()
	for _, bad := range []RequestEdits{
		{Reason: "r"},
		{Reason: "r", Edits: []TicketEdit{{Ticket: "XY-4767", Remove: []string{"Rows list actions"}}}},
		{Reason: "r", Edits: []TicketEdit{{Ticket: "XY-4767", RemoveClauses: []string{"gap@v1.2#7.s9"}}}},
		{Reason: "r", Edits: []TicketEdit{{Ticket: "XY-4773", Remove: []string{"Some other criterion"}}}},
	} {
		if err := CheckRequestEdits(bad, n); err == nil {
			t.Errorf("%+v: want refused", bad)
		}
	}
	ok := RequestEdits{Reason: "r", Edits: []TicketEdit{{Ticket: "XY-4767", Add: []string{"y"}, AddClauses: []string{"gap@v1.2#7.s9"}}}}
	if err := CheckRequestEdits(ok, n); err != nil {
		t.Errorf("%+v: %v", ok, err)
	}
	if !slices.Contains(n.Clauses, "gap@v1.2#7.s9") {
		t.Fatal("fixture")
	}
}
