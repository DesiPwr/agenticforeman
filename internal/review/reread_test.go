package review

import (
	"context"
	"strings"
	"testing"
)

const (
	moved = "The screen shows the totals"
	kept  = "The API returns the totals"
)

// tracker stands in for the ticket's criteria in the tracker, as the
// scheduler's Reread reads them: a note comes back once, on the read that
// first sees a change.
type tracker struct {
	criteria string
	seen     string
	reads    int
}

func (tr *tracker) reread(context.Context) (string, string) {
	tr.reads++
	if tr.seen == "" || tr.seen == tr.criteria {
		tr.seen = tr.criteria
		return tr.criteria, ""
	}
	tr.seen = tr.criteria
	return tr.criteria, "The ticket's criteria changed in the tracker. Build to these now:\n" + tr.criteria + "\n"
}

// A criterion moved off the ticket in the
// tracker between the builder's work and the next QA is not checked by
// that QA, nor by the review after it.
func TestACriterionRemovedBeforeQAIsNotChecked(t *testing.T) {
	tr := &tracker{criteria: "* " + moved + "\n* " + kept}
	agents := &fakeAgents{t: t, qas: []string{qaMissed}, reviews: []string{clean}}
	agents.onResume = func() { tr.criteria = "* " + kept }
	i := in(t)
	i.Criteria = tr.criteria
	i.Reread = tr.reread
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(agents.qaStarts) != 2 {
		t.Fatalf("outcome = %+v after %d QA runs, want a pass on the second", out, len(agents.qaStarts))
	}
	if !strings.Contains(agents.qaStarts[0].Prompt, moved) {
		t.Errorf("first QA was not given the criteria as they were:\n%s", agents.qaStarts[0].Prompt)
	}
	for name, p := range map[string]string{"second QA": agents.qaStarts[1].Prompt, "review": agents.starts[0].Prompt} {
		if strings.Contains(p, moved) || !strings.Contains(p, kept) {
			t.Errorf("%s checks the criteria as they were, not as they are:\n%s", name, p)
		}
	}
	if tr.reads < 3 {
		t.Errorf("criteria read %d times, want once before each QA and the review", tr.reads)
	}
}

// The builder's next fix prompt after a change says the criteria changed
// and gives the new list.
func TestTheNextFixPromptGivesTheChangedCriteria(t *testing.T) {
	tr := &tracker{criteria: "* " + moved + "\n* " + kept}
	agents := &fakeAgents{t: t, qas: []string{qaMissed, qaMissed}, reviews: []string{clean}}
	agents.onResume = func() { tr.criteria = "* " + kept }
	i := in(t)
	i.Criteria = tr.criteria
	i.Reread = tr.reread
	if _, err := gate(t, agents, passing()).Run(context.Background(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.resumes) != 2 {
		t.Fatalf("%d fix rounds, want 2", len(agents.resumes))
	}
	if strings.Contains(agents.resumes[0].Prompt, "criteria changed") {
		t.Errorf("first fix prompt says the criteria changed before they did:\n%s", agents.resumes[0].Prompt)
	}
	if p := agents.resumes[1].Prompt; !strings.Contains(p, "criteria changed") || !strings.Contains(p, "* "+kept) {
		t.Errorf("second fix prompt does not give the changed criteria:\n%s", p)
	}
}

// With no Reread, the gate judges the criteria it was given, as before.
func TestNoRereadKeepsTheCriteriaGiven(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	if _, err := gate(t, agents, passing()).Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(agents.qaStarts[0].Prompt, input.Criteria) || !strings.Contains(agents.starts[0].Prompt, input.Criteria) {
		t.Errorf("QA or review lost the criteria given:\n%s\n%s", agents.qaStarts[0].Prompt, agents.starts[0].Prompt)
	}
}
