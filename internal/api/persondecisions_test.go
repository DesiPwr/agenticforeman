package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) OpenDecisions(_ context.Context) ([]PersonDecision, error) {
	if f.empty {
		return nil, f.record("open decisions")
	}
	// Hold left nil, as a backend may: the answer still lists [].
	return []PersonDecision{{ID: 7, RunID: 44, Question: "Add actor fields?", Tickets: []string{"DEV-137", "DEV-138"},
		Options: []string{"v3", "keep v2"}, Recommended: 1, Reason: "needed", State: "open"}}, f.record("open decisions")
}

func (f *fakeBackend) AnswerDecision(_ context.Context, id int64, o AnswerOptions) (PersonDecision, error) {
	err := f.record("answer %d %s %s %s", id, o.Option, o.Note, o.By)
	switch id {
	case 8:
		return PersonDecision{}, fmt.Errorf("decision 8 already answered: %w", ErrConflict)
	case 9:
		return PersonDecision{}, fmt.Errorf("decision 9: %w", ErrNotFound)
	}
	return PersonDecision{ID: id, State: "answered", Answer: 2, AnsweredBy: o.By, Note: o.Note}, err
}

func (f *fakeBackend) Decision(_ context.Context, id int64) (PersonDecision, error) {
	err := f.record("decision %d", id)
	if id == 9 {
		return PersonDecision{}, fmt.Errorf("decision 9: %w", ErrNotFound)
	}
	// Lists left nil, as a backend may: the answer still lists [].
	return PersonDecision{ID: id, State: "answered", Answer: 1, AnsweredBy: "naresh"}, err
}

func (f *fakeBackend) TicketDecisions(_ context.Context, key string) ([]PersonDecision, error) {
	err := f.record("ticket decisions %s", key)
	if f.empty {
		return nil, err
	}
	return []PersonDecision{{ID: 7, Tickets: []string{key}, Hold: []string{key}, Options: []string{"v3", "keep v2"},
		Applied: []AppliedStep{{Ticket: key, Step: "criteria", Detail: "Criteria rewritten."}}}}, err
}

func TestServerReadsOneDecision(t *testing.T) {
	tests := []struct {
		path string
		code int
		call string
		want []string
	}{
		{"/decisions/7", http.StatusOK, "decision 7", []string{`"id":7`, `"answered_by":"naresh"`, `"options":[]`, `"applied":[]`}},
		{"/decisions/9", http.StatusNotFound, "decision 9", nil},
		{"/decisions/x", http.StatusBadRequest, "", nil},
	}
	for _, tt := range tests {
		b := &fakeBackend{}
		got := call(t, newTestServer(t, b), "GET", tt.path, "")
		if got.code != tt.code || b.lastCall() != tt.call {
			t.Fatalf("GET %s = %d %s, call %q; want %d", tt.path, got.code, got.body, b.lastCall(), tt.code)
		}
		for _, w := range tt.want {
			if !strings.Contains(got.body, w) {
				t.Errorf("GET %s body %s does not contain %s", tt.path, got.body, w)
			}
		}
	}
}

func TestServerListsATicketsDecisions(t *testing.T) {
	for _, empty := range []bool{false, true} {
		b := &fakeBackend{empty: empty}
		got := call(t, newTestServer(t, b), "GET", "/tickets/DEV-138/decisions", "")
		if got.code != http.StatusOK || b.lastCall() != "ticket decisions DEV-138" {
			t.Fatalf("GET /tickets/DEV-138/decisions = %d %s, call %q", got.code, got.body, b.lastCall())
		}
		want := []string{`"id":7`, `"hold":["DEV-138"]`, `"applied":[{`, `"step":"criteria"`}
		if empty {
			want = []string{"[]"}
		}
		for _, w := range want {
			if !strings.Contains(got.body, w) {
				t.Errorf("body %s does not contain %s", got.body, w)
			}
		}
	}
}

func TestServerListsOpenDecisions(t *testing.T) {
	for _, empty := range []bool{false, true} {
		b := &fakeBackend{empty: empty}
		got := call(t, newTestServer(t, b), "GET", "/decisions/open", "")
		if got.code != http.StatusOK || b.lastCall() != "open decisions" {
			t.Fatalf("GET /decisions/open = %d %s, call %q", got.code, got.body, b.lastCall())
		}
		want := []string{`"id":7`, `"options":["v3","keep v2"]`, `"hold":[]`, `"recommended":1`}
		if empty {
			want = []string{"[]"}
		}
		for _, w := range want {
			if !strings.Contains(got.body, w) {
				t.Errorf("body %s does not contain %s", got.body, w)
			}
		}
	}
}

func TestServerAnswersADecision(t *testing.T) {
	tests := []struct {
		name, path, body string
		code             int
		call             string
	}{
		{"answered", "/decisions/7/answer", `{"option":"2","note":"not now","by":"naresh"}`, http.StatusOK, "answer 7 2 not now naresh"},
		{"who answered defaults to the browser", "/decisions/7/answer", `{"option":"2"}`, http.StatusOK, "answer 7 2  " + browserBy},
		{"already answered", "/decisions/8/answer", `{"option":"1","by":"naresh"}`, http.StatusConflict, "answer 8 1  naresh"},
		{"unknown", "/decisions/9/answer", `{"option":"1","by":"naresh"}`, http.StatusNotFound, "answer 9 1  naresh"},
		{"no option", "/decisions/7/answer", `{"by":"naresh"}`, http.StatusBadRequest, ""},
		{"bad id", "/decisions/x/answer", `{"option":"1"}`, http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), "POST", tt.path, tt.body)
			if got.code != tt.code {
				t.Fatalf("POST %s = %d %s, want %d", tt.path, got.code, got.body, tt.code)
			}
			if b.lastCall() != tt.call {
				t.Errorf("backend call = %q, want %q", b.lastCall(), tt.call)
			}
		})
	}
}

func TestClientDecisions(t *testing.T) {
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	ctx := context.Background()
	open, err := c.OpenDecisions(ctx)
	if err != nil || len(open) != 1 || open[0].ID != 7 {
		t.Fatalf("OpenDecisions = %+v, %v", open, err)
	}
	d, err := c.AnswerDecision(ctx, 7, AnswerOptions{Option: "2", Note: "n", By: "naresh"})
	if err != nil || d.Answer != 2 || b.lastCall() != "answer 7 2 n naresh" {
		t.Fatalf("AnswerDecision = %+v, %v (call %q)", d, err, b.lastCall())
	}
	if _, err := c.AnswerDecision(ctx, 8, AnswerOptions{Option: "1", By: "naresh"}); err == nil || !strings.Contains(err.Error(), "already answered") {
		t.Errorf("a second answer err = %v, want the conflict", err)
	}
	if d, err = c.Decision(ctx, 7); err != nil || d.AnsweredBy != "naresh" || b.lastCall() != "decision 7" {
		t.Errorf("Decision = %+v, %v (call %q)", d, err, b.lastCall())
	}
	held, err := c.TicketDecisions(ctx, "DEV-138")
	if err != nil || len(held) != 1 || len(held[0].Applied) != 1 || b.lastCall() != "ticket decisions DEV-138" {
		t.Errorf("TicketDecisions = %+v, %v (call %q)", held, err, b.lastCall())
	}
}

func (f *fakeBackend) AskDecision(_ context.Context, id int64, o AskOptions) (PersonDecision, error) {
	err := f.record("%s", strings.TrimSpace(fmt.Sprintf("ask %d %s", id, o.Title)))
	switch id {
	case 8:
		return PersonDecision{}, fmt.Errorf("decision 8 already answered: %w", ErrConflict)
	case 9:
		return PersonDecision{}, fmt.Errorf("decision 9: %w", ErrNotFound)
	case 10:
		return PersonDecision{}, fmt.Errorf("the tracker cannot file questions: %w", ErrInvalid)
	}
	return PersonDecision{ID: id, State: "open", TrackerKey: "J-1", TrackerURL: "https://jira.example/J-1", Asked: "asked in J-1"}, err
}

func TestServerAsksADecisionInTheTracker(t *testing.T) {
	tests := []struct {
		name, path string
		code       int
		call       string
	}{
		{"asked", "/decisions/7/ask", http.StatusOK, "ask 7"},
		{"already answered", "/decisions/8/ask", http.StatusConflict, "ask 8"},
		{"unknown", "/decisions/9/ask", http.StatusNotFound, "ask 9"},
		{"tracker cannot file", "/decisions/10/ask", http.StatusBadRequest, "ask 10"},
		{"bad id", "/decisions/x/ask", http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), "POST", tt.path, "")
			if got.code != tt.code || b.lastCall() != tt.call {
				t.Fatalf("POST %s = %d %s, call %q; want %d", tt.path, got.code, got.body, b.lastCall(), tt.code)
			}
		})
	}
	b := &fakeBackend{}
	if got := call(t, newTestServer(t, b), "POST", "/decisions/7/ask", `{"title":" Net or gross?"}`); got.code != http.StatusOK ||
		b.lastCall() != "ask 7 Net or gross?" {
		t.Fatalf("POST with a title = %d %s, call %q; want the title passed on", got.code, got.body, b.lastCall())
	}
	d, err := newTestClient(t, b, testToken).AskDecision(context.Background(), 7, AskOptions{})
	if err != nil || d.TrackerKey != "J-1" || d.Asked != "asked in J-1" || b.lastCall() != "ask 7" {
		t.Errorf("AskDecision = %+v, %v (call %q)", d, err, b.lastCall())
	}
}

func (f *fakeBackend) MarkDecisionApplied(_ context.Context, id int64, o AppliedOptions) (PersonDecision, error) {
	err := f.record("%s", strings.TrimSpace(fmt.Sprintf("applied %d %s %s", id, o.By, o.Note)))
	switch id {
	case 8:
		return PersonDecision{}, fmt.Errorf("decision 8 is applied already: %w", ErrConflict)
	case 9:
		return PersonDecision{}, fmt.Errorf("decision 9: %w", ErrNotFound)
	}
	return PersonDecision{ID: id, State: "answered", AppliedBy: o.By, AppliedNote: o.Note}, err
}

// An operator marks an answer applied by hand, saying who and why; one
// applied already is a conflict.
func TestServerMarksADecisionAppliedByHand(t *testing.T) {
	tests := []struct {
		name, path, body string
		code             int
		call             string
	}{
		{"marked", "/decisions/7/applied", `{"by":"naresh","note":" moved it in Jira "}`, http.StatusOK, "applied 7 naresh moved it in Jira"},
		{"applied already", "/decisions/8/applied", `{"by":"naresh"}`, http.StatusConflict, "applied 8 naresh"},
		{"unknown", "/decisions/9/applied", `{"by":"naresh"}`, http.StatusNotFound, "applied 9 naresh"},
		{"bad id", "/decisions/x/applied", "", http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			got := call(t, newTestServer(t, b), "POST", tt.path, tt.body)
			if got.code != tt.code || b.lastCall() != tt.call {
				t.Fatalf("POST %s = %d %s, call %q; want %d and %q", tt.path, got.code, got.body, b.lastCall(), tt.code, tt.call)
			}
		})
	}
	b := &fakeBackend{}
	d, err := newTestClient(t, b, testToken).MarkDecisionApplied(context.Background(), 7, AppliedOptions{By: "ann", Note: "done by hand"})
	if err != nil || d.AppliedBy != "ann" || d.AppliedNote != "done by hand" {
		t.Errorf("MarkDecisionApplied = %+v, %v; want it marked by ann with the note", d, err)
	}
}
