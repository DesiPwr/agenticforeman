package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// reviewFailedWhileTestRuns is a head whose review check failed while the
// rest of CI still runs.
func reviewFailedWhileTestRuns(head string) github.CIStatus {
	return github.CIStatus{HeadSHA: head, Reported: 2, Pending: []string{"test"},
		Failed: []github.FailedCheck{{Name: "Claude review", JobID: 9}},
		Checks: []github.CheckResult{{Name: "Claude review", Result: github.ResultFailed}, {Name: "test", Result: github.ResultPending}}}
}

// Afm waits only for the review checks before it reads their
// verdicts, not the whole run: a failed review goes to its fix round while
// the other checks still run.
func TestAFailedReviewCheckGoesToAFixRoundWhileOtherChecksStillRun(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, reviewFailedWhileTestRuns("h1"))
	s.cfg.ReviewChecks = []string{"ai-review / Claude review"}
	ci.comments = map[string]string{"Claude review": "## Needs work\n\n1. AC 3 has no test"}
	r.builder.onResume = func(string) {
		ci.mu.Lock()
		defer ci.mu.Unlock()
		ci.statuses = []github.CIStatus{passedOn("h2")}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "AC 3 has no test") {
		t.Fatalf("resumes = %q, want one fix round with the review's comment", prompts)
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A review acted on early has no log read yet. When
// its comment then cannot be read, the builder still gets its findings
// from the job's own output, never only the check's name.
func TestAnEarlyReviewWhoseCommentIsLostHandsTheBuilderItsJobOutput(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, reviewFailedWhileTestRuns("h1"))
	s.cfg.ReviewChecks = []string{"Claude review"}
	ci.comments = map[string]string{"Claude review": "## Needs work"}
	ci.commentLimit = 1
	ci.logs = map[int64]string{9: "REVIEW-FINDINGS: the description repeats the Fix section; keep one copy"}
	r.builder.onResume = func(string) {
		ci.mu.Lock()
		defer ci.mu.Unlock()
		ci.statuses = []github.CIStatus{passedOn("h2")}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "the description repeats the Fix section") {
		t.Fatalf("resumes = %q, want one fix round holding the review job's output", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A failed review that left no comment while it ran has no verdict to act
// on early, and its log is not read until the whole run finishes: afm
// waits for the run, so a review that failed for GitHub's 502 is rerun as
// infrastructure rather than spend a fix round.
func TestAFailedReviewWithNoCommentWaitsForTheRunAndIsRerunAsInfrastructure(t *testing.T) {
	t.Parallel()
	early := reviewFailedWhileTestRuns("h1")
	full := github.CIStatus{HeadSHA: "h1", Reported: 2,
		Failed: []github.FailedCheck{{Name: "Claude review", JobID: 9, Log: "gh: Server Error (HTTP 502)"}}}
	r, ci, s := ciRig(t, early, early, early, full, pendingOn("h1"), passedOn("h1"))
	s.cfg.ReviewChecks = []string{"Claude review"}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := r.resumes(); len(got) != 0 {
		t.Fatalf("resumes = %q, want no fix round for an infrastructure failure", got)
	}
	if acts := CIActions(r.ciEvents(t)); len(acts) != 1 || acts[0].Rule != RuleInfra || !slices.Equal(ci.rerunJobs(), []int64{9}) {
		t.Errorf("CI actions = %+v, reruns %v, want one infrastructure rerun of job 9", acts, ci.rerunJobs())
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A review with no comment yet is asked again until commentGrace after it
// finished, as its workflow may still be writing it; then no more.
func TestAReviewWithNoCommentIsAskedAgainOnlyWithinTheGrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	ci := &fakeCI{}
	s.d.CI = ci
	now := time.Now()
	s.cfg.Clock = func() time.Time { return now }
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5}
	recent := []github.FailedCheck{{Name: "Claude review", JobID: 9, Completed: now.Add(-time.Minute)}}
	if s.reviewsCommented(ctx, l, "DEV-1", recent) {
		t.Fatal("a review with no comment counted as commented")
	}
	ci.comments = map[string]string{"Claude review": "Needs work"}
	if !s.reviewsCommented(ctx, l, "DEV-1", recent) {
		t.Fatal("a comment written within the grace was not seen")
	}
	old := []github.FailedCheck{{Name: "Claude review", JobID: 10, Completed: now.Add(-time.Hour)}}
	ci.comments = nil
	s.reviewsCommented(ctx, l, "DEV-1", old)
	ci.comments = map[string]string{"Claude review": "Needs work"}
	if s.reviewsCommented(ctx, l, "DEV-1", old) {
		t.Fatal("a review past the grace was asked again")
	}
}

func TestReviewsToActOn(t *testing.T) {
	t.Parallel()
	review := github.FailedCheck{Name: "Claude review", JobID: 9}
	other := github.FailedCheck{Name: "lint", JobID: 4}
	reviews := []string{"ai-review / Claude review", "Spec review"}
	cases := map[string]struct {
		st      github.CIStatus
		reviews []string
		want    []string
	}{
		"a failed review while tests run": {
			st: github.CIStatus{Pending: []string{"test"}, Failed: []github.FailedCheck{review, other}}, reviews: reviews, want: []string{"Claude review"}},
		"a review still running": {
			st: github.CIStatus{Pending: []string{"test", "Spec review"}, Failed: []github.FailedCheck{review}}, reviews: reviews},
		"no review failed": {
			st: github.CIStatus{Pending: []string{"test"}, Failed: []github.FailedCheck{other}}, reviews: reviews},
		"a cancelled review": {
			st: github.CIStatus{Pending: []string{"test"}, Failed: []github.FailedCheck{{Name: "Claude review", JobID: 9, Cancelled: true}}}, reviews: reviews},
		"no review checks named": {
			st: github.CIStatus{Pending: []string{"test"}, Failed: []github.FailedCheck{review}}},
		"nothing still runs": {
			st: github.CIStatus{Failed: []github.FailedCheck{review}}, reviews: reviews},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := reviewsToActOn(c.st, c.reviews)
			if ok != (c.want != nil) {
				t.Fatalf("act = %v, want %v", ok, c.want != nil)
			}
			if !ok {
				return
			}
			if names := checkNames(got.Failed); !slices.Equal(names, c.want) {
				t.Errorf("failed = %q, want %q", names, c.want)
			}
			if len(got.Pending) != 0 {
				t.Errorf("pending = %q, want none: the act waits on nothing else", got.Pending)
			}
		})
	}
}
