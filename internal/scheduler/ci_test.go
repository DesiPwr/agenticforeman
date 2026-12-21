package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeCI is GitHub's checks on one pull request: each read takes the next
// scripted status, and the last one repeats.
// errs, when set, are returned first, one a read.
type fakeCI struct {
	mu       sync.Mutex
	statuses []github.CIStatus
	errs     []error
	reads    int
	reruns   []int64
	rerunAt  []time.Time // when each of reruns was asked
	// failedReruns are the jobs each RerunFailed was given.
	failedReruns [][]int64
	// failedRerunErrs are what each RerunFailed returns in turn; nil asks.
	failedRerunErrs []error
	comments        map[string]string // a review check's comment, by check name
	// commentLimit, when set, is how many comment reads succeed; later
	// ones fail, as a rate limit would.
	commentLimit, commentReads int
	logs                       map[int64]string // a job's log read on demand, by job
	logReads                   []int64
	// gated is how many of the first statuses each repeat until afm asks
	// for a rerun, rather than moving on at the next read.
	gated  int
	ignore []string // the checks the last read was told to ignore
	// fixed are pull requests whose checks always read the same, beside
	// the scripted one.
	fixed map[int]github.CIStatus
}

func (f *fakeCI) ignored() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ignore)
}

func (f *fakeCI) ReviewComment(_ context.Context, _ int, check github.FailedCheck) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.comments[check.Name]
	f.commentReads++
	if !ok || (f.commentLimit > 0 && f.commentReads > f.commentLimit) {
		return "", errors.New("no comment by the check's workflow")
	}
	return c, nil
}

func (f *fakeCI) JobLog(_ context.Context, job int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logReads = append(f.logReads, job)
	return f.logs[job]
}

func (f *fakeCI) CIStatus(_ context.Context, pr int, ignore []string) (github.CIStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.fixed[pr]; ok {
		return st, nil
	}
	f.reads++
	f.ignore = ignore
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return github.CIStatus{}, err
		}
	}
	st := f.statuses[0]
	if len(f.statuses) > 1 && f.gated == 0 {
		f.statuses = f.statuses[1:]
	}
	return st, nil
}

// rerunAsked moves a gated script on: its next status comes once afm asked
// for a rerun, however many reads it takes.
func (f *fakeCI) rerunAsked() {
	if f.gated > 0 && len(f.statuses) > 1 {
		f.gated--
		f.statuses = f.statuses[1:]
	}
}

func (f *fakeCI) Rerun(_ context.Context, job int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reruns = append(f.reruns, job)
	f.rerunAt = append(f.rerunAt, time.Now())
	f.rerunAsked()
	return nil
}

func (f *fakeCI) RerunFailed(_ context.Context, jobs []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.failedRerunErrs) > 0 {
		err := f.failedRerunErrs[0]
		f.failedRerunErrs = f.failedRerunErrs[1:]
		if err != nil {
			return err
		}
	}
	f.failedReruns = append(f.failedReruns, slices.Clone(jobs))
	f.rerunAsked()
	return nil
}

// rerunFailed are the jobs each RerunFailed was given, in order.
func (f *fakeCI) rerunFailed() [][]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.failedReruns)
}

func (f *fakeCI) rerunTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rerunAt)
}

func (f *fakeCI) rerunJobs() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reruns)
}

// script replaces the statuses still to be read, the last repeating.
func (f *fakeCI) script(statuses ...github.CIStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = statuses
}

func (f *fakeCI) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func failedOn(head string, job int64, log string, changed ...string) github.CIStatus {
	return github.CIStatus{HeadSHA: head, Reported: 1, Changed: changed,
		Failed: []github.FailedCheck{{Name: "test", JobID: job, Log: log}}}
}

func passedOn(head string) github.CIStatus { return github.CIStatus{HeadSHA: head, Reported: 1} }

func pendingOn(head string) github.CIStatus {
	return github.CIStatus{HeadSHA: head, Reported: 1, Pending: []string{"test"}}
}

// ciRig is a rig whose pull request waits for a person to merge it, with
// CI scripted by statuses.
func ciRig(t *testing.T, statuses ...github.CIStatus) (*rig, *fakeCI, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	ci := &fakeCI{statuses: statuses}
	s := r.scheduler(t, 1)
	s.d.CI = ci
	return r, ci, s
}

func (r *rig) ciEvents(t *testing.T) []store.Event {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", CIEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func (r *rig) ciKinds(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, e := range r.ciEvents(t) {
		out = append(out, e.Kind)
	}
	return out
}

func (r *rig) ciState(t *testing.T) (string, int) {
	t.Helper()
	return CIState(r.ciEvents(t))
}

func (r *rig) resumes() []string {
	r.builder.mu.Lock()
	defer r.builder.mu.Unlock()
	var out []string
	for _, q := range r.builder.resumes {
		out = append(out, q.Prompt)
	}
	return out
}

func (r *rig) publishes(key string) int {
	r.shipper.mu.Lock()
	defer r.shipper.mu.Unlock()
	return r.shipper.publishes[key]
}

func TestFailingCIGoesBackToTheSameBuilderAndTheFixTurnsItGreen(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestA\n    a_test.go:12: want 1, got 2"
	r, ci, s := ciRig(t, failedOn("h1", 7, log, "internal/a.go", "internal/a_test.go"), passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{"test", "a_test.go:12: want 1, got 2", "round 1 of 2", "Never push"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt %q does not name %q", prompts[0], want)
		}
	}
	r.builder.mu.Lock()
	session := r.builder.resumes[0].SessionID
	r.builder.mu.Unlock()
	if session != "sess-DEV-1" {
		t.Errorf("resumed session %q, want the builder's own", session)
	}
	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none: the log names a file the branch changed", got)
	}
	// The fix goes through the usual gate before it is pushed.
	r.gate.mu.Lock()
	reviews := r.gate.runs["DEV-1"]
	r.gate.mu.Unlock()
	if reviews != 2 || r.publishes("DEV-1") != 2 {
		t.Errorf("reviewed %d and published %d times, want twice each", reviews, r.publishes("DEV-1"))
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	if st, rounds := r.ciState(t); st != CIPassed || rounds != 1 {
		t.Errorf("CI state = %s after %d rounds, want passed after 1", st, rounds)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// With the operator's switch to re-run a failed check once turned off, a
// failure the branch's changes cannot have caused goes to a fix round,
// not a rerun.
func TestWithReRunsSwitchedOffAFlakyFailureGoesToAFixRound(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, failedOn("h1", 7, "dial tcp: connection reset by peer", "internal/a.go"), passedOn("h2"))
	s.cfg.RerunFailed = func(context.Context) bool { return false }
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none: re-runs are switched off", got)
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAFailureInFilesTheBranchDidNotChangeIsRerunOnceAndPasses(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, failedOn("h1", 7, "dial tcp: connection reset by peer", "internal/a.go"), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round spent on a rerun that passed", got)
	}
	if got, want := r.ciKinds(t), []string{EventCIRerun, EventCIPending, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAFailedReviewCheckGoesStraightToAFixRoundWithItsComment(t *testing.T) {
	t.Parallel()
	review := github.FailedCheck{Name: "Claude review", JobID: 9, Log: "verdict: needs-work, see the comment"}
	failed := github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"internal/a.go"}, Failed: []github.FailedCheck{review}}
	r, ci, s := ciRig(t, failed, passedOn("h2"))
	s.cfg.ReviewChecks = []string{"ai-review / Claude review"}
	ci.comments = map[string]string{"Claude review": "## Needs work\n\n1. AC 3 has no test"}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none: a review's verdict does not change on a rerun", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{"Claude review", "verdict: needs-work", "AC 3 has no test"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt %q does not hold %q", prompts[0], want)
		}
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || acts[0].Action != CIActionFixRound || acts[0].Round != 1 || len(acts[0].Checks) != 1 ||
		acts[0].Checks[0].Name != "Claude review" || !strings.Contains(acts[0].Checks[0].Why, "review") {
		t.Errorf("CI actions = %+v, want one fix round for the review check, saying it is a review", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A review check afm was not told about whose comment on the head carries a
// blocking verdict is a real failure, whatever its log says: its log never
// names the files, and a rerun gives the same verdict.
func TestACheckWithABlockingVerdictGoesToTheBuilderWithItsFindingsNotARerun(t *testing.T) {
	t.Parallel()
	verdict := "<!-- REVIEW-FINDINGS\n{\"status\": \"BLOCKING\", \"must_fix\": [{\"why\": \"AC 3 has no test\"}]}\n-->"
	for name, log := range map[string]string{
		"log names no file":             "Process completed with exit code 1.",
		"log looks like infrastructure": "gh: Server Error (HTTP 502)\nProcess completed with exit code 1.",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			review := github.FailedCheck{Name: "ai-review / Claude review", JobID: 9, Log: log}
			failed := github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"internal/a.go"}, Failed: []github.FailedCheck{review}}
			r, ci, s := ciRig(t, failed, passedOn("h2"))
			ci.comments = map[string]string{review.Name: verdict}
			done := runAsync(context.Background(), s)
			waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

			if got := ci.rerunJobs(); len(got) != 0 {
				t.Errorf("reran %v, want none: the verdict is blocking", got)
			}
			prompts := r.resumes()
			if len(prompts) != 1 || !strings.Contains(prompts[0], "AC 3 has no test") {
				t.Fatalf("resumes = %q, want one fix round holding the verdict's findings", prompts)
			}
			acts := CIActions(r.ciEvents(t))
			if len(acts) != 1 || acts[0].Action != CIActionFixRound || !strings.Contains(acts[0].Checks[0].Why, "blocking") {
				t.Errorf("CI actions = %+v, want one fix round saying the verdict is blocking", acts)
			}
			r.personMerges(t, "DEV-1")
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
		})
	}
}

// A bot comment with no blocking finding leaves the log test in charge: a
// log naming no changed file is still rerun once.
func TestACheckWithANonBlockingVerdictIsStillRerunAsFlaky(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, failedOn("h1", 7, "dial tcp: connection reset by peer", "internal/a.go"), pendingOn("h1"), passedOn("h1"))
	ci.comments = map[string]string{"test": "REVIEW-FINDINGS\nstatus: PASS\nmust_fix: []"}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if acts := CIActions(r.ciEvents(t)); len(acts) != 1 || acts[0].Rule != RuleFlaky {
		t.Errorf("CI actions = %+v, want one rerun decided by %q", acts, RuleFlaky)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAReviewCheckWhoseCommentCannotBeReadStillGetsItsLog(t *testing.T) {
	t.Parallel()
	review := github.FailedCheck{Name: "Claude review", JobID: 9, Log: "verdict: needs-work"}
	r, ci, s := ciRig(t, github.CIStatus{HeadSHA: "h1", Reported: 1, Failed: []github.FailedCheck{review}}, passedOn("h2"))
	s.cfg.ReviewChecks = []string{"Claude review"}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "verdict: needs-work") || !strings.Contains(prompts[0], "could not be read") {
		t.Errorf("resumes = %q, want one fix round with the log and a note that the comment could not be read", prompts)
	}
	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCIActionsSayWhyEachCheckWasRerunOrFixed(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t,
		failedOn("h1", 7, "dial tcp: connection reset by peer", "internal/a.go"),
		pendingOn("h1"),
		failedOn("h1", 8, "dial tcp: connection reset by peer", "internal/a.go"),
		passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	acts := CIActions(r.ciEvents(t))
	if len(acts) != 2 || acts[0].Action != CIActionRerun || acts[1].Action != CIActionFixRound {
		t.Fatalf("CI actions = %+v, want a rerun then a fix round", acts)
	}
	if why := acts[0].Checks[0].Why; !strings.Contains(why, "names none of the files") {
		t.Errorf("rerun why = %q, want the log naming none of the changed files", why)
	}
	if acts[0].Rule != RuleFlaky {
		t.Errorf("rerun rule = %q, want %q", acts[0].Rule, RuleFlaky)
	}
	if why := acts[1].Checks[0].Why; !strings.Contains(why, "after a rerun") {
		t.Errorf("fix round why = %q, want it failing again after a rerun", why)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestASecondFailureAfterARerunIsReal(t *testing.T) {
	t.Parallel()
	flaky := "dial tcp: connection reset by peer"
	r, ci, s := ciRig(t,
		failedOn("h1", 7, flaky, "internal/a.go"),
		failedOn("h1", 7, flaky, "internal/a.go"), // the rerun has not begun yet
		failedOn("h1", 8, flaky, "internal/a.go"),
		passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once and never again", got)
	}
	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %q, want one fix round after the second failure", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// lockedBuffer is a log sink safe for the goroutines a run starts.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // a strings.Builder never fails
}

func (l *lockedBuffer) lines(substr string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.Lines(l.b.String()) {
		if strings.Contains(line, substr) {
			out = append(out, line)
		}
	}
	return out
}

// On a private repository on the free plan GitHub would not show
// the branch rules, and the failing check was never acted on.
func TestAFailureWithBranchRulesNotReadableStillGoesBackToTheBuilder(t *testing.T) {
	t.Parallel()
	why := "gh api repos/o/r/rules/branches/main: HTTP 403: Upgrade to GitHub Pro"
	failed := failedOn("h1", 7, "a_test.go:12: want 1, got 2", "a_test.go")
	failed.RulesUnreadable = why
	passed := passedOn("h2")
	passed.RulesUnreadable = why
	r, ci, s := ciRig(t, failed, passed)
	var logs lockedBuffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	reads := ci.readCount()
	waitFor(t, "more polls", func() bool { return ci.readCount() >= reads+3 })

	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %d, want the failure sent back to the builder once", len(got))
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	if got := logs.lines("branch rules not readable"); len(got) != 1 || !strings.Contains(got[0], "Upgrade to GitHub Pro") {
		t.Errorf("rules lines = %q, want one, with GitHub's reason, over many polls", got)
	}
	if got := CIReason(r.ciEvents(t)); !strings.Contains(got, "not waited for") || !strings.Contains(got, "Upgrade to GitHub Pro") {
		t.Errorf("CIReason = %q, want it to say a required check not reported is not waited for, and why", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAReadErrorIsLoggedOncePerChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	broken, limited := errors.New("connection reset"), errors.New("rate limited")
	s.d.CI = &fakeCI{statuses: []github.CIStatus{pendingOn("h1")},
		errs: []error{broken, broken, broken, limited, limited, nil, broken}}
	var logs lockedBuffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5}
	for range 7 {
		l.ciDue = true
		s.checkCI(ctx, l)
	}
	got := logs.lines("read CI checks")
	if len(got) != 3 {
		t.Fatalf("read error lines = %q, want one per change: broken, limited, broken again after a good read", got)
	}
	for i, want := range []string{"connection reset", "rate limited", "connection reset"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("line %d = %q, want %q", i, got[i], want)
		}
	}
}

// A rate limit's text counts down to the reset on every read, so it is
// still one error until GitHub's message changes.
func TestARateLimitIsLoggedOnceWhileItCountsDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	limited := func(wait time.Duration) error {
		return fmt.Errorf("gh api repos/o/r/pulls/5: %w", &github.RateLimitError{RetryAfter: wait, Message: "API rate limit exceeded"})
	}
	s.d.CI = &fakeCI{statuses: []github.CIStatus{pendingOn("h2")},
		errs: []error{limited(90 * time.Second), limited(60 * time.Second), limited(30 * time.Second)}}
	var logs lockedBuffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5}
	for range 3 {
		l.ciDue = true
		s.checkCI(ctx, l)
	}
	if got := logs.lines("read CI checks"); len(got) != 1 {
		t.Errorf("read error lines = %q, want one while the rate limit counts down", got)
	}
}

func TestCIStillRedAfterTwoFixRoundsStalls(t *testing.T) {
	t.Parallel()
	log := "a_test.go:12: want 1, got 2"
	r, _, s := ciRig(t, failedOn("h1", 1, log, "a_test.go"), failedOn("h2", 2, log, "a_test.go"), failedOn("h3", 3, log, "a_test.go"))
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.resumes(); len(got) != 2 {
		t.Errorf("resumes = %d, want 2 fix rounds", len(got))
	}
	assertStalledNaming(t, r, []string{"test", "2 fix rounds", "pull request 100"})
	want := []string{EventCIFailed, EventCIFixRound, EventCIFailed, EventCIFixRound, EventCIFailed, EventCIStalled}
	if got := r.ciKinds(t); !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	evs := r.ciEvents(t)
	var body ciBody
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &body); err != nil {
		t.Fatalf("stall event body %q: %v", evs[len(evs)-1].Body, err)
	}
	if !slices.Equal(body.Checks, []string{"test"}) || body.Round != 2 || !strings.Contains(body.Kept, "refs/afm/recovery/DEV-1/1") {
		t.Errorf("stall event = %+v, want the failing check, round 2 and the recovery ref", body)
	}
	if st, rounds := r.ciState(t); st != CIStalled || rounds != 2 {
		t.Errorf("CI state = %s after %d rounds, want stalled after 2", st, rounds)
	}
}

// The required summary's own log names nothing, but the shard
// that failed under it names a changed file, so it is a fix round at once,
// not a rerun, and the builder sees the shard's log.
func TestAFailedSummaryBringsTheLogOfTheShardThatFailed(t *testing.T) {
	t.Parallel()
	summary := github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"internal/x/x.go"},
		Failed: []github.FailedCheck{{Name: "Integration Tests", JobID: 20, Log: "An integration shard did not succeed",
			Related: []github.JobLog{{Name: "Integration Shard 3", JobID: 23, Log: "--- FAIL: TestX\n    x.go:9: boom"}}}}}
	r, ci, s := ciRig(t, summary, passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none: the shard's log names a changed file", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{"Integration Tests", "An integration shard did not succeed", "Integration Shard 3", "x.go:9: boom"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt %q does not carry %q", prompts[0], want)
		}
	}
	acts := CIActions(r.ciEvents(t))
	want := []CILog{{Check: "Integration Tests", Job: 20}, {Check: "Integration Shard 3", Job: 23, For: "Integration Tests"}}
	if len(acts) != 1 || acts[0].Action != CIActionFixRound || acts[0].Round != 1 || acts[0].Head != "h1" ||
		!slices.Equal(acts[0].Logs, want) || acts[0].At.IsZero() {
		t.Fatalf("CI actions = %+v, want fix round 1 on h1 sending %+v", acts, want)
	}
	if got := acts[0].Checks; len(got) != 1 || got[0].Why != whyNamesAFile {
		t.Errorf("fix round checks = %+v, want the summary fixed because a shard's log names a changed file", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestARunningCheckIsWaitedFor(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, github.CIStatus{HeadSHA: "h1", Reported: 2, Pending: []string{"lint"},
		Failed: []github.FailedCheck{{Name: "test", JobID: 7, Log: "a.go:1: boom"}}, Changed: []string{"a.go"}})
	done := runAsync(context.Background(), s)
	waitFor(t, "a few CI reads", func() bool { return ci.readCount() >= 3 })
	passes(t, r, 3)

	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want none while a check still runs", got)
	}
	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want nothing while a check still runs", got)
	}
	if got := r.ciKinds(t); !slices.Equal(got, []string{EventCIPending}) {
		t.Errorf("CI events = %q, want pending once", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A check failed but the rules did not
// require it, so afm said CI passed with no checks named. Every check now
// counts, the read is told the ignored ones, and each verdict names every
// check it was made from.
func TestEachCIVerdictListsEveryCheckAndTheReadSkipsIgnoredOnes(t *testing.T) {
	t.Parallel()
	swagger := github.CheckResult{Name: "Swagger specs match annotations", Result: github.ResultFailed}
	test := github.CheckResult{Name: "test", Result: github.ResultPassed}
	deploy := github.CheckResult{Name: "deploy", Result: github.ResultFailed, Ignored: true}
	failed := github.CIStatus{HeadSHA: "h1", Reported: 2, Changed: []string{"api/spec.go"},
		Failed: []github.FailedCheck{{Name: swagger.Name, JobID: 7, Log: "api/spec.go: annotations differ"}},
		Checks: []github.CheckResult{test, swagger, deploy}}
	swagger.Result = github.ResultPassed
	passed := github.CIStatus{HeadSHA: "h2", Reported: 2, Checks: []github.CheckResult{test, swagger, deploy}}
	r, ci, s := ciRig(t, failed, passed)
	s.cfg.CIIgnore = []string{"deploy"}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.ignored(); !slices.Equal(got, []string{"deploy"}) {
		t.Errorf("CI read told to ignore %q, want the configured deploy", got)
	}
	if got := r.resumes(); len(got) != 1 || !strings.Contains(got[0], swagger.Name) {
		t.Errorf("resumes = %q, want one fix round for the check the rules do not require", got)
	}
	want := map[string][]CIResult{
		EventCIFailed: {{Name: "test", Result: "passed"}, {Name: swagger.Name, Result: "failed"}, {Name: "deploy", Result: "failed", Ignored: true}},
		EventCIPassed: {{Name: "test", Result: "passed"}, {Name: swagger.Name, Result: "passed"}, {Name: "deploy", Result: "failed", Ignored: true}},
	}
	evs := r.ciEvents(t)
	for _, e := range evs {
		w, ok := want[e.Kind]
		if !ok {
			continue
		}
		var b ciBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(b.Results, w) {
			t.Errorf("%s results = %+v, want %+v", e.Kind, b.Results, w)
		}
	}
	if got := CIResults(evs); !slices.Equal(got, want[EventCIPassed]) {
		t.Errorf("CIResults = %+v, want the passed verdict's", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCIResultsAreTheLastVerdicts(t *testing.T) {
	t.Parallel()
	ev := func(kind, body string) store.Event { return store.Event{Kind: kind, Body: body} }
	evs := []store.Event{
		ev(EventCIFailed, `{"results":[{"name":"lint","result":"failed"}]}`),
		ev(EventCIFixRound, `{"checks":["lint"]}`),
		ev(EventCIPending, `{"results":[{"name":"lint","result":"pending"}]}`),
	}
	if got, want := CIResults(evs), []CIResult{{Name: "lint", Result: "pending"}}; !slices.Equal(got, want) {
		t.Errorf("CIResults = %+v, want %+v", got, want)
	}
	if got := CIResults(nil); got != nil {
		t.Errorf("CIResults(nil) = %+v, want none", got)
	}
}

func TestPassedOnIsTheRunsLastVerdictOnThatHead(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 18, 20, 0, 0, time.UTC)
	ev := func(kind, head string, mins int) store.Event {
		return store.Event{Kind: kind, Body: `{"head":"` + head + `"}`, CreatedAt: at.Add(time.Duration(mins) * time.Minute)}
	}
	tests := []struct {
		name   string
		evs    []store.Event
		head   string
		want   bool
		wantAt time.Time
	}{
		{name: "passed on the head", evs: []store.Event{ev(EventCIPending, "h2", 0), ev(EventCIPassed, "h2", 5)}, head: "h2",
			want: true, wantAt: at.Add(5 * time.Minute)},
		{name: "passed on an older head", evs: []store.Event{ev(EventCIPassed, "h1", 0)}, head: "h2"},
		{name: "failed after it passed", evs: []store.Event{ev(EventCIPassed, "h2", 0), ev(EventCIFailed, "h2", 1)}, head: "h2"},
		{name: "a fix round after it passed", evs: []store.Event{ev(EventCIPassed, "h2", 0), ev(EventCIFixRound, "h2", 1)}, head: "h2"},
		{name: "an older head's verdict after it", evs: []store.Event{ev(EventCIPassed, "h2", 0), ev(EventCIFailed, "h1", 1)}, head: "h2",
			want: true, wantAt: at},
		{name: "no head", evs: []store.Event{ev(EventCIPassed, "", 0)}, head: ""},
		{name: "nothing", head: "h2"},
	}
	for _, tt := range tests {
		got, ok := PassedOn(tt.evs, tt.head)
		if ok != tt.want || !got.Equal(tt.wantAt) {
			t.Errorf("%s: PassedOn = %v, %v; want %v, %v", tt.name, got, ok, tt.wantAt, tt.want)
		}
	}
}

func TestNamesAFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		log     string
		changed []string
		want    bool
	}{
		{log: "    a_test.go:12: want 1", changed: []string{"internal/x/a_test.go"}, want: true},
		{log: "/home/runner/work/r/r/internal/x/a.go:3:1: unused", changed: []string{"internal/x/a.go"}, want: true},
		{log: "Error: internal/x/a.go:3", changed: []string{"internal/x/a.go"}, want: true},
		{log: "ba.go:3: no", changed: []string{"internal/x/a.go"}},
		{log: "dial tcp: connection reset", changed: []string{"internal/x/a.go"}},
		{log: "", changed: []string{"a.go"}},
	}
	for _, tt := range tests {
		if got := namesAFile(tt.log, tt.changed); got != tt.want {
			t.Errorf("namesAFile(%q, %v) = %v, want %v", tt.log, tt.changed, got, tt.want)
		}
	}
}

func TestCIState(t *testing.T) {
	t.Parallel()
	ev := func(kind string) store.Event { return store.Event{Kind: kind} }
	st, rounds := CIState([]store.Event{ev(EventCIFailed), ev(EventCIFixRound), ev(EventCIPending), ev(EventCIFailed), ev(EventCIFixRound)})
	if st != CIFixing || rounds != 2 {
		t.Errorf("CIState = %s, %d; want fixing, 2", st, rounds)
	}
	if st, rounds := CIState(nil); st != "" || rounds != 0 {
		t.Errorf("CIState(nil) = %q, %d; want nothing", st, rounds)
	}
}
