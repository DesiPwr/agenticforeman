package review

import (
	"context"
	"strings"
	"testing"
)

const chargeback = "A chargeback shows on every statement it covers"

var qaOnChargeback = qaBlock(`{"findings": [{"severity": "must-fix", "file": "search.go", "line": 4, ` +
	`"summary": "Criterion not met: \"A chargeback shows on every statement it covers\": the search's chargeback field is empty"}]}`)

func requesting(id int64) func(context.Context) []Requested {
	return func(context.Context) []Requested { return []Requested{{Decision: id, Criterion: chargeback}} }
}

// QA fails a ticket on the criterion its builder asked
// to move. While the request is open, the gate gives no fix round for it
// and does not stall: the ticket waits on the decision.
func TestQAMustFixOnARequestedCriterionWaitsInsteadOfStalling(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaOnChargeback}, reviews: []string{clean}}
	i := in(t)
	i.Requested = requesting(7)
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(out.Waiting) != 1 || out.Waiting[0].Decision != 7 || len(out.Aside) != 1 {
		t.Fatalf("outcome = %+v, want it waiting on decision 7 with QA's finding set aside", out)
	}
	if len(agents.resumes) != 0 {
		t.Errorf("builder got %d fix rounds for a criterion under request, want none", len(agents.resumes))
	}
	if !strings.Contains(agents.qaStarts[0].Prompt, chargeback) || !strings.Contains(agents.qaStarts[0].Prompt, "decision 7") {
		t.Errorf("QA prompt does not name the criterion under request:\n%s", agents.qaStarts[0].Prompt)
	}
	if r := out.Report(); !strings.Contains(r, "waits") || !strings.Contains(r, "decision 7") {
		t.Errorf("report = %q, want it to say the ticket waits on decision 7", r)
	}
}

// Other findings still go back to the builder; only the requested
// criterion is set aside.
func TestOtherFindingsStillGoBackWhileARequestIsOpen(t *testing.T) {
	both := qaBlock(`{"findings": [{"severity": "must-fix", "file": "search.go", "line": 4, "summary": "` + chargeback + ` fails"},` +
		`{"severity": "must-fix", "file": "api.go", "line": 9, "summary": "criterion 2: empty list returns 500"}]}`)
	agents := &fakeAgents{t: t, qas: []string{both, qaOnChargeback}, reviews: []string{clean}}
	i := in(t)
	i.Requested = requesting(7)
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.resumes) != 1 || strings.Contains(agents.resumes[0].Prompt, chargeback) || !strings.Contains(agents.resumes[0].Prompt, "empty list") {
		t.Fatalf("resumes = %+v, want one fix round for the other finding only", agents.resumes)
	}
	if len(out.Waiting) != 1 || out.Rounds != 1 {
		t.Errorf("outcome = %+v, want it waiting after one fix round", out)
	}
}

// With no open request, the same finding stalls the ticket as before.
func TestNoRequestStallsAsBefore(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaOnChargeback, qaOnChargeback, qaOnChargeback}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(out.Waiting) != 0 || len(agents.resumes) != 2 {
		t.Fatalf("outcome = %+v after %d resumes, want a stall after 2 fix rounds", out, len(agents.resumes))
	}
}

// OnCriterion matches a finding to the criterion a request would move,
// quoted or closely paraphrased, and nothing else.
func TestOnCriterion(t *testing.T) {
	tests := []struct {
		summary string
		want    bool
	}{
		{"Criterion not met: \"A chargeback shows on every statement it covers\" fails for the search", true},
		{"a CHARGEBACK shows on every statement it covers, not in history", true},
		{"chargeback statement covers: missing every shows", true},
		{"The refunds list is not sorted", false},
		{"chargeback missing", false},
	}
	for _, tt := range tests {
		if got := OnCriterion(tt.summary, chargeback); got != tt.want {
			t.Errorf("OnCriterion(%q) = %v, want %v", tt.summary, got, tt.want)
		}
	}
}
