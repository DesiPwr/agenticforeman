package hub

import (
	"encoding/json"
	"testing"
)

// questions are the run's builder question events, each checked to be
// about DEV-1.
func (f fixture) questions(t *testing.T) []QuestionBody {
	t.Helper()
	var got []QuestionBody
	for _, e := range f.events(t) {
		if e.Kind != EventBuilderQuestion {
			continue
		}
		var q QuestionBody
		if err := json.Unmarshal([]byte(e.Body), &q); err != nil {
			t.Fatal(err)
		}
		if e.Subject != "DEV-1" {
			t.Errorf("subject = %q, want the ticket", e.Subject)
		}
		got = append(got, q)
	}
	return got
}

func TestBuilderQuestionsToTheArchitectAreRecorded(t *testing.T) {
	tests := []struct {
		name string
		to   string
		kind string
		want bool
	}{
		{name: "blocking", to: RoleArchitect, kind: "blocking", want: true},
		{name: "question", to: RoleArchitect, kind: "question", want: true},
		{name: "info is not a question", to: RoleArchitect, kind: "info"},
		{name: "a question to another builder", to: "builder-DEV-2", kind: "question"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			b := f.server(t, RoleBuilder, BuilderName("DEV-1"), "DEV-1")
			call(t, b, "send", `{"to":"`+tt.to+`","kind":"`+tt.kind+`","body":"Which table holds invoices?"}`)
			got := f.questions(t)
			if !tt.want {
				if len(got) != 0 {
					t.Errorf("recorded %+v, want no question", got)
				}
				return
			}
			if len(got) != 1 || got[0].Message == 0 || got[0].Ticket != "DEV-1" || got[0].Agent != "builder-DEV-1" ||
				got[0].Question != "Which table holds invoices?" || got[0].Kind != tt.kind {
				t.Errorf("recorded %+v, want the one question with its message, ticket and text", got)
			}
		})
	}
}
