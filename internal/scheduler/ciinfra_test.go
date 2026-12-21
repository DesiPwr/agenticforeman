package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// bad502 is a PR conventions check's log: gh
// got a 502 from GitHub. It names a file the branch changed, so only
// knowing the failure for GitHub's keeps it from a fix round.
const bad502 = "checking internal/a.go\ngh: Server Error (HTTP 502)\n##[error]Process completed with exit code 1."

// infraOn is head h1 with job failed on bad502.
func infraOn(job int64) github.CIStatus {
	return failedOn("h1", job, bad502, "internal/a.go")
}

// A check that failed with GitHub's 502 is rerun by afm, not sent to the
// builder as a fix round.
func TestAnInfrastructureFailureIsRerunWithoutAFixRound(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, infraOn(7), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round for GitHub's 502", got)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || acts[0].Action != CIActionRerun || !strings.Contains(acts[0].Checks[0].Why, "HTTP 502") {
		t.Errorf("CI actions = %+v, want one rerun naming the 502", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A second infrastructure failure on the same head is rerun once more after
// the backoff; a third holds the ticket on an operator decision to rerun or
// wait. Answering rerun reruns the failed jobs, never the builder.
func TestInfrastructureFailuresAreRerunTwiceThenHeld(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, infraOn(7), infraOn(8), infraOn(9), pendingOn("h1"), passedOn("h1"))
	ci.gated = 3
	s.d.Decisions = r.store
	s.cfg.CIInfraBackoff = 50 * time.Millisecond
	done := runAsync(context.Background(), s)
	ctx := context.Background()

	var d store.PersonDecision
	waitFor(t, "a decision on CI", func() bool {
		open, err := r.store.RepoOpenPersonDecisions(ctx, r.runID)
		if err != nil || len(open) == 0 {
			return false
		}
		d = open[0]
		return true
	})
	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7, 8}) {
		t.Errorf("reran %v, want jobs 7 then 8", got)
	}
	if at := ci.rerunTimes(); len(at) == 2 && at[1].Sub(at[0]) < s.cfg.CIInfraBackoff {
		t.Errorf("second rerun came %v after the first, want the backoff of %v", at[1].Sub(at[0]), s.cfg.CIInfraBackoff)
	}
	want := "CI keeps failing for infrastructure reasons: test: gh: Server Error (HTTP 502)"
	if d.Question != want || d.Asker != decision.AskerAfm || d.Kind != store.PersonDecisionOperator ||
		!slices.Equal(d.Hold, []string{"DEV-1"}) || len(d.Options) != 2 ||
		!strings.Contains(strings.ToLower(d.Options[0]), "re-run") || !strings.Contains(strings.ToLower(d.Options[1]), "wait") {
		t.Errorf("decision = %+v, want afm's operator decision %q holding DEV-1, to re-run or wait", d, want)
	}
	waitForTicket(t, r, "DEV-1", StateHeld, decision.Waits(d))
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round for infrastructure failures", got)
	}

	r.answerAndApply(t, d.ID)
	waitFor(t, "CI green after the person's rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	if got := ci.rerunFailed(); len(got) != 1 || !slices.Equal(got[0], []int64{9}) {
		t.Errorf("rerun --failed got %v, want job 9's run once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want the answer to rerun CI, not resume the builder", got)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A failure in the code still goes to the builder, with no rerun.
func TestACodeFailureStillGoesToTheBuilder(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestA\n    a_test.go:12: want 1, got 2\nFAIL"
	r, ci, s := ciRig(t, failedOn("h1", 7, log, "internal/a_test.go"), passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none for a test failure", got)
	}
	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %q, want one fix round", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The architect held a ticket whose
// check failed on GitHub's 502, and the person answered "re-run the job".
// afm reruns the failed jobs itself, as no builder can, and waits on CI
// again; the architect is not asked to apply it and the builder is not
// resumed.
func TestARerunAnswerRerunsTheFailedJobsNotTheBuilder(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	ctx := context.Background()
	d, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "PR Conventions failed on GitHub's 502; how to go on with DEV-1?", Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"},
		Options: []string{"Re-run the job", "Rebuild it"}, Recommended: 1, Reason: "nothing in the code to fix"})
	if err != nil {
		t.Fatal(err)
	}
	ci := &fakeCI{statuses: []github.CIStatus{infraOn(9), pendingOn("h1"), passedOn("h1")}, gated: 1,
		fixed: map[int]github.CIStatus{200: pendingOn("h2")}}
	arch := &fakeArchitect{}
	s := r.brokered(t, 1, arch)
	s.d.Decisions = r.store
	s.d.CI = ci
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	passes(t, r, 5)

	r.answerAndApply(t, d.ID)
	waitFor(t, "DEV-1's CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	if got := ci.rerunFailed(); len(got) != 1 || !slices.Equal(got[0], []int64{9}) {
		t.Errorf("rerun --failed got %v, want job 9's run once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no builder resumed for a rerun", got)
	}
	if got := arch.seenApplies(); len(got) != 0 {
		t.Errorf("the architect was asked to apply %d decisions, want afm to rerun it itself", len(got))
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A check the pack names in [ci] reviews whose log
// GitHub would not serve, a 503, is not rerun as infrastructure: it goes to
// the fix round with the review's comment as its note.
func TestAnUnreadableLogOnANamedReviewCheckIsNotRerun(t *testing.T) {
	t.Parallel()
	unread := github.UnreadLog(errors.New("gh: Service Unavailable (HTTP 503)"))
	review := github.FailedCheck{Name: "requirements-review", JobID: 9, Log: unread}
	r, ci, s := ciRig(t, github.CIStatus{HeadSHA: "h1", Reported: 1, Failed: []github.FailedCheck{review}}, passedOn("h2"))
	s.cfg.ReviewChecks = []string{"requirements-review"}
	ci.comments = map[string]string{"requirements-review": "Copy the timings and the ticket key into the pull request description."}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none: the review's log was unread, not its infrastructure broken", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "Copy the timings") {
		t.Fatalf("resumes = %q, want one fix round with the review's comment", prompts)
	}
	if acts := CIActions(r.ciEvents(t)); len(acts) != 1 || acts[0].Action != CIActionFixRound {
		t.Errorf("CI actions = %+v, want one fix round", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A check that is not a review, whose log could not be read for a 5xx, is
// still rerun as before: nothing says its failure is the code's.
func TestAnUnreadableLogOnAnOrdinaryCheckIsStillInfrastructure(t *testing.T) {
	t.Parallel()
	unread := github.UnreadLog(errors.New("gh: Service Unavailable (HTTP 503)"))
	r, ci, s := ciRig(t, failedOn("h1", 7, unread), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if acts := CIActions(r.ciEvents(t)); len(acts) != 1 || acts[0].Rule != RuleInfra || !slices.Equal(ci.rerunJobs(), []int64{7}) {
		t.Errorf("CI actions = %+v, reruns %v, want one infrastructure rerun of job 7", acts, ci.rerunJobs())
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
