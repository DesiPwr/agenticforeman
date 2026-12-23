package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workflows"
)

var ciTiming = review.CIStep{Criterion: "internal/app tests run in under 4 minutes in CI", Check: "test", MaxSeconds: 240}

// qaLeavesForCI makes each review of the rig's ticket pass with QA leaving
// steps for the CI step, recorded as the real gate records a QA round.
func qaLeavesForCI(t *testing.T, r *rig, steps ...review.CIStep) {
	t.Helper()
	r.gate.outcomes["DEV-1"] = review.Outcome{Passed: true, CIStep: steps}
	r.gate.onRun = func(key string, _ int) {
		body, err := json.Marshal(review.Recorded{Started: time.Now(), Findings: []review.Finding{}, CIStep: steps})
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: review.EventQAFindings, Subject: key, Body: string(body)}); err != nil {
			t.Error(err)
		}
	}
}

// passedIn is a head whose one check, test, passed after running for took.
func passedIn(head string, took time.Duration) github.CIStatus {
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	return github.CIStatus{HeadSHA: head, Reported: 1,
		Checks: []github.CheckResult{{Name: "test", Result: github.ResultPassed, Started: start, Completed: start.Add(took)}}}
}

// A criterion asking for a CI timing passed QA before the pull
// request existed, and CI within the time keeps it passed.
func TestACICriterionThatHoldsLeavesCIPassed(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedIn("h1", 3*time.Minute))
	qaLeavesForCI(t, r, ciTiming)
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want none: the criterion holds", got)
	}
	if body := r.shipper.work("DEV-1").Summary; !strings.Contains(body, "Checked at the CI step") || !strings.Contains(body, ciTiming.Criterion) {
		t.Errorf("pull request body does not say the criterion is checked at the CI step:\n%s", body)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// CI that passes but runs past the criterion's time goes back to the
// builder like any other CI failure, and the fix that brings it under
// passes.
func TestACICriterionTheCIResultBreaksGoesBackToTheBuilder(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, passedIn("h1", 5*time.Minute+12*time.Second), passedIn("h2", 3*time.Minute))
	qaLeavesForCI(t, r, ciTiming)
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{ciTiming.Criterion, "5m12s", "4m0s", "round 1 of 2"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt does not name %q:\n%s", want, prompts[0])
		}
	}
	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none", got)
	}
	if got, want := r.ciKinds(t), []string{EventCIFailed, EventCIFixRound, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || len(acts[0].Checks) != 1 || acts[0].Checks[0].Why != whyCriterion {
		t.Errorf("CI actions = %+v, want one fix round for the criterion", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCIStepFailures(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	checks := []github.CheckResult{
		{Name: "test", Result: github.ResultPassed, Started: start, Completed: start.Add(3 * time.Minute)},
		{Name: "lint", Result: github.ResultPassed},
		{Name: "docs", Result: github.ResultFailed, Ignored: true},
	}
	tests := []struct {
		name string
		step review.CIStep
		want string // in the failure's log; empty means it holds
	}{
		{"every check passed", review.CIStep{Criterion: "CI is green"}, ""},
		{"check passed", review.CIStep{Criterion: "lint runs", Check: "lint"}, ""},
		{"workflow / job name", review.CIStep{Criterion: "tests run", Check: "CI / test", MaxSeconds: 240}, ""},
		{"within time", review.CIStep{Criterion: "fast", Check: "test", MaxSeconds: 180}, ""},
		{"over time", review.CIStep{Criterion: "fast", Check: "test", MaxSeconds: 120}, "took 3m0s"},
		{"no such check", review.CIStep{Criterion: "e2e runs", Check: "e2e"}, "no CI check named e2e"},
		{"ignored check failed", review.CIStep{Criterion: "docs build", Check: "docs"}, "failed"},
		{"no timing", review.CIStep{Criterion: "lint fast", Check: "lint", MaxSeconds: 60}, "no timing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ciStepFailures([]review.CIStep{tt.step}, github.CIStatus{HeadSHA: "h1", Checks: checks}, localChecks{})
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("failures = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0].Log, tt.want) || !strings.Contains(got[0].Name, tt.step.Criterion) {
				t.Errorf("failures = %+v, want one naming the criterion and %q", got, tt.want)
			}
		})
	}
}

// recordRun records a run of check name on head as run_check's runner does.
func recordRun(t *testing.T, r *rig, res checkrun.Result) {
	t.Helper()
	body, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: checkrun.EventFinished, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// QA left "the e2e flows pass" for the CI step, naming a
// check no workflow runs on a pull request. The builder's recorded run of
// it on the head meets it: CI passes on GitHub's own checks, no fix round,
// no decision.
func TestALocalOnlyCriterionIsMetByTheRecordedRunOnHead(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedIn("h1", time.Minute))
	s.cfg.LocalChecks = []string{"make e2e"}
	recordRun(t, r, ranOn("make e2e", "h1", true))
	qaLeavesForCI(t, r, review.CIStep{Criterion: "the new flows pass in the e2e suite", Check: "e2e"})
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want none: the recorded run on head meets it", got)
	}
	if ds, err := r.store.ListDecisions(context.Background(), r.runID); err != nil || len(ds) != 0 {
		t.Errorf("decisions = %+v, %v; want none for a local-only check", ds, err)
	}
	if body := r.shipper.work("DEV-1").Summary; !strings.Contains(body, "## Local-only checks") || !strings.Contains(body, "make e2e") {
		t.Errorf("pull request body does not cite afm's record of the local-only check:\n%s", body)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A recorded run on an older commit does not meet it: the builder gets a
// fix round telling it to run the check with run_check on the head.
func TestALocalOnlyCriterionRunOnAnOlderCommitGoesBackToTheBuilder(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedIn("h1", time.Minute), passedIn("h2", time.Minute))
	s.cfg.LocalChecks = []string{"make e2e"}
	recordRun(t, r, ranOn("make e2e", "h0", true))
	qaLeavesForCI(t, r, review.CIStep{Criterion: "the new flows pass in the e2e suite", Check: "e2e"})
	r.builder.onResume = func(string) { recordRun(t, r, ranOn("make e2e", "h2", true)) }
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the run on head", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "run_check") || !strings.Contains(prompts[0], "h0") {
		t.Errorf("resumes = %q, want one fix round naming the old commit and run_check", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The pull request cites afm's record of each local-only check on the head
// it opens with: command, result, commit and who ran it.
func TestWithLocalRuns(t *testing.T) {
	t.Parallel()
	loc := localChecks{configured: []string{"make e2e", "make smoke"},
		runs: []checkrun.Result{ranOn("make e2e", "h0", false), ranOn("make e2e", "h2", true), ranOn("make test", "h2", true)}}
	steps := []review.CIStep{{Criterion: "e2e flows pass", Check: "e2e"}, {Criterion: "CI green", Check: "test"}}
	got := withLocalRuns("Built it.", steps, loc, "h2")
	for _, want := range []string{"Built it.", "## Local-only checks", "`make e2e` passed on h2", "run by builder", "recorded by afm",
		"`make smoke`: no run recorded by afm on h2"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "make test") {
		t.Errorf("summary cites a check CI runs on pull requests:\n%s", got)
	}
	if got := withLocalRuns("Built it.", steps, localChecks{}, "h2"); got != "Built it." {
		t.Errorf("with no local-only check the summary is unchanged, got:\n%s", got)
	}
}

// e2eDispatchOnly is a worktree whose only workflow runs e2e by hand.
func e2eDispatchOnly(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	wf := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wf, "e2e.yml"), []byte("name: E2E\non:\n  workflow_dispatch:\njobs:\n  e2e:\n    runs-on: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A check only a workflow_dispatch workflow runs, which no
// run check or local_only command matches, cannot be run through
// run_check, so no fix round can produce afm's record. The ticket is held
// for a person, naming the setting that makes it runnable, never looped
// through fix rounds.
func TestALocalOnlyCriterionNoRunCheckCanRunIsHeldForAPerson(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedIn("h1", time.Minute))
	r.sandboxes.dir = e2eDispatchOnly(t)
	qaLeavesForCI(t, r, review.CIStep{Criterion: "the new flows pass in the e2e suite", Check: "e2e"})
	done := runAsync(context.Background(), s)
	// The inbox and the timeline say which check and criterion held it.
	const named = `check "e2e", criterion "the new flows pass in the e2e suite"`
	waitForTicket(t, r, "DEV-1", StateHeld, CILocalUnrunnableHold+" ("+named+")")
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want none: no builder can run the check", got)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventCIHeld)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, `check \"e2e\"`) || !strings.Contains(evs[0].Body, "the new flows pass") {
		t.Errorf("ci_held events = %+v, %v; want one naming %s", evs, err, named)
	}
	wantNoNotes(t, r, "DEV-1")
}

// The same check with a run check that runs it (here the run's own make
// e2e) goes to the builder, who can run it with run_check.
func TestALocalOnlyCriterionARunCheckCanRunGoesToTheBuilder(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedIn("h1", time.Minute), passedIn("h2", time.Minute))
	r.sandboxes.dir = e2eDispatchOnly(t)
	r.gate.checks = review.CheckList{Checks: []review.Check{{Name: "make e2e", Command: "make e2e"}}, Timeout: time.Minute}
	qaLeavesForCI(t, r, review.CIStep{Criterion: "the new flows pass in the e2e suite", Check: "e2e"})
	r.builder.onResume = func(string) { recordRun(t, r, ranOn("make e2e", "h2", true)) }
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the run on head", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	if prompts := r.resumes(); len(prompts) != 1 || !strings.Contains(prompts[0], "run_check") {
		t.Errorf("resumes = %q, want one fix round naming run_check", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// ranOn is a recorded run of check name on a clean worktree at head.
func ranOn(name, head string, passed bool) checkrun.Result {
	tree := &checkoutput.Tree{Head: head}
	return checkrun.Result{Name: name, Command: name, By: "builder", Passed: passed, Took: time.Minute, Before: tree, After: tree}
}

// A criterion naming a check the repo runs only locally is met by
// afm's recorded run of it on the pull request's head, never by waiting for
// a GitHub check no workflow runs on a pull request.
func TestCIStepLocalOnlyChecks(t *testing.T) {
	t.Parallel()
	green := github.CIStatus{HeadSHA: "h2", Checks: []github.CheckResult{{Name: "test", Result: github.ResultPassed}}}
	wfs := workflows.Set{
		workflows.Parse("ci.yml", "name: CI\non: [pull_request]\njobs:\n  test:\n    runs-on: x\n  lint:\n    runs-on: x\n"),
		workflows.Parse("e2e.yml", "name: E2E\non:\n  workflow_dispatch:\njobs:\n  e2e:\n    runs-on: x\n"),
	}
	dirty := ranOn("make e2e", "h2", true)
	dirty.Before = &checkoutput.Tree{Head: "h2", Files: map[string]string{"a.go": "M "}}
	e2e := review.CIStep{Criterion: "e2e flows pass", Check: "e2e"}
	conf := []string{"make e2e"}
	tests := []struct {
		name string
		loc  localChecks
		step review.CIStep
		want string // in the failure's log; empty means it holds
	}{
		{"configured, passed on head", localChecks{configured: conf, runs: []checkrun.Result{ranOn("make e2e", "h2", true)}}, e2e, ""},
		{"configured, named by command", localChecks{configured: conf, runs: []checkrun.Result{ranOn("make e2e", "h2", true)}},
			review.CIStep{Criterion: "e2e flows pass", Check: "make e2e"}, ""},
		{"workflow with no PR trigger, passed on head", localChecks{workflows: wfs, runs: []checkrun.Result{ranOn("make e2e", "h2", true)}},
			review.CIStep{Criterion: "e2e flows pass", Check: "E2E / e2e"}, ""},
		{"run on an older commit", localChecks{configured: conf, runs: []checkrun.Result{ranOn("make e2e", "h1", true)}}, e2e, "on commit h1, not h2"},
		{"older pass, newer fail on head", localChecks{configured: conf,
			runs: []checkrun.Result{ranOn("make e2e", "h2", true), ranOn("make e2e", "h2", false)}}, e2e, "failed on h2"},
		{"run on a dirty worktree", localChecks{configured: conf, runs: []checkrun.Result{dirty}}, e2e, "uncommitted"},
		{"never run", localChecks{configured: conf}, e2e, "run_check"},
		{"over its time", localChecks{configured: conf, runs: []checkrun.Result{ranOn("make e2e", "h2", true)}},
			review.CIStep{Criterion: "e2e fast", Check: "e2e", MaxSeconds: 30}, "took 1m0s"},
		{"a PR check is still read from GitHub", localChecks{workflows: wfs, runs: []checkrun.Result{ranOn("make test", "h2", false)}},
			review.CIStep{Criterion: "tests pass", Check: "test"}, ""},
		// A check GitHub reported on the head is read
		// from GitHub, even one afm would class as local only.
		{"reported on GitHub though local only", localChecks{configured: []string{"make test"}},
			review.CIStep{Criterion: "tests pass", Check: "test"}, ""},
		{"a PR check missing on GitHub still fails there", localChecks{workflows: wfs, runs: []checkrun.Result{ranOn("make lint", "h2", true)}},
			review.CIStep{Criterion: "lint passes", Check: "lint"}, "no CI check named lint"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ciStepFailures([]review.CIStep{tt.step}, green, tt.loc)
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("failures = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0].Log, tt.want) {
				t.Errorf("failures = %+v, want one saying %q", got, tt.want)
			}
		})
	}
}
