package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// fakeReviewer is GitHub's reviews on one pull request, where ann asks for
// changes and, each time afm asks her to review again, at once asks for
// more in a new review, until she has written last.
type fakeReviewer struct {
	mu        sync.Mutex
	last      int64 // the newest review ann writes; 0 means one only
	asks      int   // re-review requests
	reads     int
	comments  []string
	rerequest []string
}

func (f *fakeReviewer) ChangeRequest(context.Context, int) (github.ChangeRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	id := min(13+int64(f.asks), max(f.last, 13))
	return github.ChangeRequest{
		Reviews: []github.ChangeReview{{ID: id, Author: "ann", Body: "Please rename Sum and test zero.", URL: "https://github.com/o/r/pull/100#pullrequestreview-13"}},
		Comments: []github.LineComment{
			{ID: 1, Author: "ann", Path: "internal/a.go", Line: 12, Body: "rename this to Total"},
			{ID: 2, Author: "ann", Path: "internal/a_test.go", Line: 40, Body: "add a case for zero"},
		},
	}, nil
}

func (f *fakeReviewer) CommentOnPR(_ context.Context, _ int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, body)
	return nil
}

func (f *fakeReviewer) RerequestReview(_ context.Context, _ int, who string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rerequest = append(f.rerequest, who)
	f.asks++
	return nil
}

func (f *fakeReviewer) state() (reads int, comments, rerequests []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads, slices.Clone(f.comments), slices.Clone(f.rerequest)
}

func reviewRig(t *testing.T, fr *fakeReviewer) (*rig, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	s := r.scheduler(t, 1)
	s.d.Reviews = fr
	return r, s
}

func (r *rig) changeKinds(t *testing.T) []string {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", ChangesEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func TestChangesRequestedGoBackToTheSameBuilderAndAfmAsksForAReReview(t *testing.T) {
	t.Parallel()
	fr := &fakeReviewer{}
	r, s := reviewRig(t, fr)
	done := runAsync(context.Background(), s)
	waitFor(t, "the reply on the review", func() bool { _, c, _ := fr.state(); return len(c) == 1 })
	// The review still stands until ann reviews again; it is not a new round.
	reads, _, _ := fr.state()
	waitFor(t, "more reads of the reviews", func() bool { n, _, _ := fr.state(); return n >= reads+3 })

	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one round of changes", prompts)
	}
	for _, want := range []string{"ann", "Please rename Sum and test zero.", "internal/a.go:12", "rename this to Total",
		"internal/a_test.go:40", "add a case for zero", "round 1 of 2", "Never push"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("prompt %q does not hold %q", prompts[0], want)
		}
	}
	r.builder.mu.Lock()
	session := r.builder.resumes[0].SessionID
	r.builder.mu.Unlock()
	if session != "sess-DEV-1" {
		t.Errorf("resumed session %q, want the builder's own", session)
	}
	r.gate.mu.Lock()
	reviews := r.gate.runs["DEV-1"]
	r.gate.mu.Unlock()
	if reviews != 2 || r.publishes("DEV-1") != 2 {
		t.Errorf("reviewed %d and published %d times, want twice each: checks, QA and review run again before the push", reviews, r.publishes("DEV-1"))
	}
	_, comments, asked := fr.state()
	for _, want := range []string{"@ann", "did it", "pullrequestreview-13", "review again"} {
		if !strings.Contains(comments[0], want) {
			t.Errorf("reply %q does not hold %q", comments[0], want)
		}
	}
	if !slices.Equal(asked, []string{"ann"}) {
		t.Errorf("re-review asked of %q, want ann", asked)
	}
	if got, want := r.changeKinds(t), []string{EventChangesRound}; !slices.Equal(got, want) {
		t.Errorf("change events = %q, want %q", got, want)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestChangesStillRequestedAfterTwoRoundsHoldTheTicket(t *testing.T) {
	t.Parallel()
	fr := &fakeReviewer{last: 15}
	r, s := reviewRig(t, fr)
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.resumes(); len(got) != 2 || !strings.Contains(got[1], "round 2 of 2") {
		t.Errorf("resumes = %q, want two rounds of changes", got)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateHeld {
		t.Errorf("state = %q, want held", got)
	}
	comments := r.tracker.commentsOn("DEV-1")
	held := comments[len(comments)-1]
	for _, want := range []string{"holding", "2 rounds", "ann", "internal/a.go:12", "rename this to Total", "internal/a_test.go:40"} {
		if !strings.Contains(held, want) {
			t.Errorf("hold comment %q does not hold %q", held, want)
		}
	}
	_, prComments, asked := fr.state()
	if len(prComments) != 3 || !strings.Contains(prComments[2], "a person") {
		t.Errorf("pull request comments = %q, want two replies and a note that a person takes it on", prComments)
	}
	if len(asked) != 2 {
		t.Errorf("re-reviews asked = %q, want one a round", asked)
	}
	want := []string{EventChangesRound, EventChangesRound, EventChangesHeld}
	if got := r.changeKinds(t); !slices.Equal(got, want) {
		t.Errorf("change events = %q, want %q", got, want)
	}
	if b := r.heldChanges(t); b.PR != 100 || b.Round != 2 || b.Review != 15 || len(b.Comments) != 2 {
		t.Errorf("held event = %+v, want pull request 100, round 2, review 15 and the two open comments", b)
	}
}

func (r *rig) heldChanges(t *testing.T) changesBody {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventChangesHeld)
	if err != nil || len(evs) != 1 {
		t.Fatalf("held events = %v, %v", evs, err)
	}
	var b changesBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil {
		t.Fatal(err)
	}
	return b
}
