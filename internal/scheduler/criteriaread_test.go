package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

const (
	oldCriteria = "## Acceptance criteria\n\n* The screen shows the totals\n* The API returns the totals"
	newCriteria = "## Acceptance criteria\n\n* The API returns the totals"
)

// reword rewords DEV-1 in the tracker, as a person editing it between
// afm's reads would.
func (f *fakeTracker) reword(desc string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.ready {
		if f.ready[i].Key == "DEV-1" {
			f.ready[i].Description = desc
		}
	}
}

func changedEvents(t *testing.T, r *rig) []criteriaBody {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventCriteriaChanged)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]criteriaBody, len(evs))
	for i, e := range evs {
		if err := json.Unmarshal([]byte(e.Body), &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// checkNewCriteria checks the build after the rewording was given the
// current criteria and told what changed, and the review gate judged them.
func checkNewCriteria(t *testing.T, r *rig, brief, prompt string) {
	t.Helper()
	if !strings.Contains(prompt, "* The API returns the totals") || strings.Contains(prompt, "The screen shows the totals\n") {
		t.Errorf("builder prompt has not the current criteria:\n%s", prompt)
	}
	for _, want := range []string{"criteria changed in the tracker", "- The screen shows the totals"} {
		if !strings.Contains(brief, want) {
			t.Errorf("builder brief lacks %q:\n%s", want, brief)
		}
	}
	if len(r.gate.inputs) == 0 {
		t.Fatal("the review gate never ran")
	}
	if got := r.gate.inputs[len(r.gate.inputs)-1].Criteria; got != "* The API returns the totals" {
		t.Errorf("review gate judged criteria %q, want the current ones", got)
	}
	evs := changedEvents(t, r)
	if len(evs) != 1 {
		t.Fatalf("criteria changed events = %+v, want one", evs)
	}
	if evs[0].Message != "criteria changed in the tracker" || !strings.Contains(evs[0].Diff, "- The screen shows the totals") {
		t.Errorf("criteria changed event = %+v, want the message and a diff", evs[0])
	}
}

func TestARetryReadsTheCriteriaFromTheTrackerAgain(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	starts := 0
	r.builder.onStart = func(string) {
		if starts++; starts == 1 {
			r.tracker.reword("Do it.\n\n" + newCriteria)
		}
	}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 2 {
		t.Fatalf("%d builders started, want a retry", len(r.builder.starts))
	}
	if strings.Contains(r.builder.starts[0].Brief, "criteria changed") {
		t.Errorf("first brief says the criteria changed:\n%s", r.builder.starts[0].Brief)
	}
	retry := r.builder.starts[1]
	checkNewCriteria(t, r, retry.Brief, retry.Prompt)
}

func TestAResumedTicketReadsTheCriteriaFromTheTrackerAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.reword("Do it.\n\n" + newCriteria)
	ctx := context.Background()
	held, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "finished"})
	if err != nil {
		t.Fatal(err)
	}
	// The run that held it read the criteria as they were then.
	body, _ := json.Marshal(criteriaBody{Title: "Title DEV-1", Criteria: "* The screen shows the totals\n* The API returns the totals"})
	if _, err := r.store.AppendEvent(ctx, store.Event{RunID: held.ID, Kind: EventCriteriaRead, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: held.ID, TicketKey: "DEV-1", By: "ana",
		Note: "the screen half moved to DEV-2", Reason: "review gate"}); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("%d builders started, want one", len(r.builder.starts))
	}
	checkNewCriteria(t, r, r.builder.starts[0].Brief, r.builder.starts[0].Prompt)
}

func TestAFixRoundReadsTheCriteriaFromTheTrackerAgain(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, failedOn("h1", 7, "--- FAIL: TestA\n    a_test.go:12: want 1, got 2", "internal/a.go", "internal/a_test.go"), passedOn("h2"))
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	r.gate.onRun = func(_ string, run int) {
		if run == 1 {
			r.tracker.reword("Do it.\n\n" + newCriteria)
		}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	r.gate.mu.Lock()
	inputs := slices.Clone(r.gate.inputs)
	r.gate.mu.Unlock()
	if len(inputs) != 2 || !strings.Contains(inputs[0].Criteria, "The screen shows the totals") {
		t.Fatalf("gate inputs = %+v, want the first review on the old criteria and a second", inputs)
	}
	checkNewCriteria(t, r, prompts[0], "* The API returns the totals")
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCriteriaDiff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		was, now criteriaBody
		want     string
	}{
		{"same", criteriaBody{Title: "A", Criteria: "* x"}, criteriaBody{Title: "A", Criteria: "* x"}, ""},
		{"item reworded", criteriaBody{Title: "A", Criteria: "* x\n* y"}, criteriaBody{Title: "A", Criteria: "* x\n* z"},
			"- y\n+ z"},
		{"title", criteriaBody{Title: "A", Criteria: "* x"}, criteriaBody{Title: "B", Criteria: "* x"},
			"title: A -> B"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := criteriaDiff(tt.was, tt.now); got != tt.want {
				t.Errorf("criteriaDiff = %q, want %q", got, tt.want)
			}
		})
	}
}
