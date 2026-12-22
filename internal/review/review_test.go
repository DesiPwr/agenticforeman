package review

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// fakeAgents scripts the builder, QA and the reviewer. Reviews are returned
// in order, one per reviewer Start; QA replies likewise, one per QA Start,
// and QA passes once its script runs out. onResume runs on each builder
// resume.
type fakeAgents struct {
	t        *testing.T
	reviews  []string
	qas      []string
	starts   []runtime.Request // reviewer starts
	qaStarts []runtime.Request
	resumes  []runtime.Request // builder resumes
	reasks   []runtime.Request // reviewer resumes
	onResume func()
	onQA     func(req runtime.Request)
	// onReview, when set, runs on each reviewer start before its reply,
	// outside the lock, and an error from it is the start's error.
	onReview func(ctx context.Context, req runtime.Request) error
	err      error
	// fixSummary, when set, is the summary each builder fix round reports.
	fixSummary string
	mu         sync.Mutex
}

func (f *fakeAgents) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	if strings.Contains(req.Brief, "```afm-qa") {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.qa(req)
	}
	if f.onReview != nil {
		if err := f.onReview(ctx, req); err != nil {
			f.mu.Lock()
			f.starts = append(f.starts, req)
			f.mu.Unlock()
			return runtime.Result{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, req)
	if f.err != nil {
		return runtime.Result{}, f.err
	}
	if len(f.reviews) == 0 {
		f.t.Fatal("reviewer started more times than the test scripted")
	}
	text := f.reviews[0]
	f.reviews = f.reviews[1:]
	return runtime.Result{SessionID: "rev", Text: text}, nil
}

func (f *fakeAgents) qa(req runtime.Request) (runtime.Result, error) {
	f.qaStarts = append(f.qaStarts, req)
	if f.onQA != nil {
		f.onQA(req)
	}
	if f.err != nil {
		return runtime.Result{}, f.err
	}
	if len(f.qas) == 0 {
		return runtime.Result{SessionID: "qa", Text: qaClean}, nil
	}
	text := f.qas[0]
	f.qas = f.qas[1:]
	return runtime.Result{SessionID: "qa", Text: text}, nil
}

func (f *fakeAgents) Resume(_ context.Context, req runtime.Request) (runtime.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Agent.Role == hub.RoleReviewer {
		f.reasks = append(f.reasks, req)
		if len(f.reviews) == 0 {
			f.t.Fatal("reviewer asked more times than the test scripted")
		}
		text := f.reviews[0]
		f.reviews = f.reviews[1:]
		return runtime.Result{SessionID: req.SessionID, Text: text}, nil
	}
	f.resumes = append(f.resumes, req)
	if f.onResume != nil {
		f.onResume()
	}
	if f.fixSummary != "" {
		return runtime.Result{SessionID: req.SessionID, Text: "fixed", Report: &runtime.Report{Status: "done", Summary: f.fixSummary}}, nil
	}
	return runtime.Result{SessionID: req.SessionID, Text: "fixed"}, nil
}

func reviewBlock(json string) string { return "Reviewed.\n\n```afm-review\n" + json + "\n```" }

var (
	clean   = reviewBlock(`{"findings": []}`)
	mustFix = reviewBlock(`{"findings": [{"severity": "must-fix", "file": "a.go", "line": 3, "summary": "nil map write"}]}`)
)

func qaBlock(json string) string { return "Tested.\n\n```afm-qa\n" + json + "\n```" }

var (
	qaClean  = qaBlock(`{"findings": []}`)
	qaMissed = qaBlock(`{"findings": [{"severity": "must-fix", "file": "api.go", "line": 9, "summary": "criterion 2: empty list returns 500"}]}`)
)

func passing() []Check {
	return []Check{{Name: "lint", Command: "true"}, {Name: "test", Command: "echo tests ok"}}
}

func gate(t *testing.T, agents *fakeAgents, checks []Check) *Gate {
	t.Helper()
	g, err := New(agents, Config{Checks: checks, MaxRounds: 2, CheckTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return g
}

var input = Input{
	Key:            "DEV-26",
	Criteria:       "* A failing branch never gets a PR",
	Dir:            "",
	BuilderSession: "builder-1",
	Base:           "origin/main",
}

// in is the test ticket in a fresh git repo with one commit, so QA's
// worktree snapshot has something real to compare.
func in(t *testing.T) Input {
	t.Helper()
	i := input
	i.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(i.Dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "main.go"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init"},
		// The base the gate compares the branch with, as a run fetches it.
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		gitIn(t, i.Dir, args...)
	}
	return i
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestCleanReviewPasses(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 0 || len(agents.resumes) != 0 {
		t.Errorf("outcome = %+v after %d resumes, want a pass with no fix rounds", out, len(agents.resumes))
	}
	if len(agents.starts) != 1 {
		t.Fatalf("reviewer started %d times, want 1", len(agents.starts))
	}
	if !strings.Contains(agents.starts[0].Prompt, input.Criteria) || !strings.Contains(agents.starts[0].Prompt, "origin/main") {
		t.Errorf("reviewer prompt lacks the criteria or base:\n%s", agents.starts[0].Prompt)
	}
	if agents.starts[0].Brief == "" {
		t.Error("reviewer started with no brief")
	}
}

func TestFailingChecksNeverPass(t *testing.T) {
	for _, failing := range []string{"lint", "test", "coverage"} {
		t.Run(failing, func(t *testing.T) { assertChecksBlock(t, failing) })
	}
}

// assertChecksBlock fails one of three checks every round and expects no
// review, two fix rounds, then a stall naming that check.
func assertChecksBlock(t *testing.T, failing string) {
	t.Helper()
	checks := append(passing(), Check{Name: "coverage", Command: "true"})
	for i := range checks {
		if checks[i].Name == failing {
			checks[i].Command = "echo " + failing + " broke >&2; exit 1"
		}
	}
	agents := &fakeAgents{t: t}
	out, err := gate(t, agents, checks).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed {
		t.Fatal("a branch failing its checks passed the gate")
	}
	if len(agents.starts) != 0 {
		t.Error("the reviewer ran although the checks failed")
	}
	if len(agents.resumes) != 2 {
		t.Fatalf("builder resumed %d times, want 2 (the round limit)", len(agents.resumes))
	}
	if len(out.Failed) != 1 || out.Failed[0].Name != failing || !strings.Contains(out.Failed[0].Output, failing+" broke") {
		t.Errorf("Failed = %+v, want %s with its output", out.Failed, failing)
	}
	if !strings.Contains(agents.resumes[0].Prompt, failing+" broke") {
		t.Errorf("builder was not shown the failure:\n%s", agents.resumes[0].Prompt)
	}
}

func TestBuilderFixesChecks(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	agents.onResume = func() { _ = os.WriteFile(filepath.Join(i.Dir, "fixed"), nil, 0o600) }
	checks := []Check{{Name: "test", Command: "test -f fixed"}}

	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 1 {
		t.Errorf("outcome = %+v, want a pass after one fix round", out)
	}
}

func TestMustFixGoesBackToTheSameBuilderSession(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 1 {
		t.Errorf("outcome = %+v, want a pass after one round", out)
	}
	if len(agents.resumes) != 1 {
		t.Fatalf("builder resumed %d times, want 1", len(agents.resumes))
	}
	r := agents.resumes[0]
	if r.SessionID != "builder-1" {
		t.Errorf("resumed session %q, want the builder's own builder-1", r.SessionID)
	}
	// The fix round runs as the ticket's builder, under its hub and hooks;
	// the reviewer runs as the ticket's reviewer, under its own: with no hub
	// name it gets no hooks, and afm's reviewer hook would never decide its
	// shell commands.
	if want := runtime.BuilderFor(in(t).Key); r.Agent != want {
		t.Errorf("fix round agent = %+v, want %+v", r.Agent, want)
	}
	if want := runtime.ReviewerFor(in(t).Key); agents.starts[0].Agent != want {
		t.Errorf("reviewer agent = %+v, want %+v", agents.starts[0].Agent, want)
	}
	if !strings.Contains(r.Prompt, "nil map write") || !strings.Contains(r.Prompt, "a.go:3") {
		t.Errorf("builder prompt lacks the finding:\n%s", r.Prompt)
	}
	// The second review re-checks the first round's findings.
	if len(agents.starts) != 2 {
		t.Fatalf("reviewer started %d times, want 2", len(agents.starts))
	}
	if !strings.Contains(agents.starts[1].Prompt, "nil map write") {
		t.Errorf("second review was not given the previous findings:\n%s", agents.starts[1].Prompt)
	}
}

func TestStallsAfterTheRoundLimitWithFindings(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, mustFix, mustFix}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed {
		t.Fatal("passed with must-fix findings open")
	}
	if len(agents.resumes) != 2 || len(agents.starts) != 3 {
		t.Errorf("resumes = %d, reviews = %d; want 2 fix rounds and 3 reviews", len(agents.resumes), len(agents.starts))
	}
	if len(out.Findings) != 1 || out.Findings[0].Summary != "nil map write" {
		t.Errorf("Findings = %+v, want the open must-fix finding", out.Findings)
	}
	report := out.Report()
	for _, want := range []string{"stalled", "nil map write", "a.go:3", "2 fix rounds"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestAgentsGetTheirOwnArgs(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{mustFix, clean}}
	g, err := New(agents, Config{
		Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second,
		ReviewerArgs: []string{"--permission-mode", "dontAsk"},
		BuilderArgs:  []string{"--permission-mode", "acceptEdits"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.starts) != 2 || len(agents.resumes) != 1 {
		t.Fatalf("starts %d, resumes %d; want 2 and 1", len(agents.starts), len(agents.resumes))
	}
	if got := agents.starts[0].Args; !slices.Equal(got, []string{"--permission-mode", "dontAsk"}) {
		t.Errorf("reviewer args = %q", got)
	}
	if got := agents.resumes[0].Args; !slices.Equal(got, []string{"--permission-mode", "acceptEdits"}) {
		t.Errorf("builder args = %q", got)
	}
}

func TestShouldFixDoesNotBlock(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{
		reviewBlock(`{"findings": [{"severity": "should-fix", "file": "b.go", "line": 1, "summary": "rename x"}]}`),
	}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(agents.resumes) != 0 {
		t.Errorf("outcome = %+v, want a pass without fix rounds", out)
	}
	if len(out.Findings) != 1 || out.Findings[0].Severity != ShouldFix {
		t.Errorf("Findings = %+v, want the should-fix kept for the PR", out.Findings)
	}
}

func TestAgentErrorsStopTheGate(t *testing.T) {
	agents := &fakeAgents{t: t, err: runtime.ErrTimeCap}
	_, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if !errors.Is(err, runtime.ErrTimeCap) {
		t.Errorf("err = %v, want ErrTimeCap", err)
	}
}

func TestCheckTimeout(t *testing.T) {
	agents := &fakeAgents{t: t}
	g, err := New(agents, Config{
		Checks:       []Check{{Name: "slow", Command: "sleep 30"}},
		MaxRounds:    0,
		CheckTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || time.Since(began) > 5*time.Second {
		t.Errorf("outcome = %+v after %v, want a quick failure", out, time.Since(began))
	}
	if len(out.Failed) != 1 || !strings.Contains(out.Failed[0].Output, "timed out") {
		t.Errorf("Failed = %+v, want a timeout", out.Failed)
	}
}

func TestChecksDoNotSeeAfmKeys(t *testing.T) {
	t.Setenv("LINEAR_API_KEY", "lin_secret")
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	checks := []Check{{Name: "env", Command: `test -z "$LINEAR_API_KEY"`}}
	g, err := New(agents, Config{Checks: checks, MaxRounds: 0, CheckTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Failed) != 0 {
		t.Errorf("a check could read LINEAR_API_KEY: %+v", out.Failed)
	}
}

func TestParseFindings(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		want    int
		wantErr bool
	}{
		{name: "clean", text: clean, want: 0},
		{name: "one must-fix", text: mustFix, want: 1},
		{name: "last block wins", text: mustFix + "\n" + clean, want: 0},
		{name: "no block", text: "fine", wantErr: true},
		{name: "bad JSON", text: reviewBlock(`{"findings": [`), wantErr: true},
		{name: "unknown severity", text: reviewBlock(`{"findings": [{"severity": "nit", "summary": "x"}]}`), wantErr: true},
		{name: "missing findings key", text: reviewBlock(`{}`), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseFindings(tt.text)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(got) != tt.want {
				t.Errorf("got %d findings, want %d", len(got), tt.want)
			}
		})
	}
}

func TestNewValidates(t *testing.T) {
	agents := &fakeAgents{t: t}
	for name, cfg := range map[string]Config{
		"no checks":          {MaxRounds: 2, CheckTimeout: time.Second},
		"negative rounds":    {Checks: passing(), MaxRounds: -1, CheckTimeout: time.Second},
		"no check timeout":   {Checks: passing(), MaxRounds: 2},
		"check with no name": {Checks: []Check{{Command: "true"}}, MaxRounds: 2, CheckTimeout: time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New(agents, cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
}

// TestReviewerKnowsTheChecksPassed: a reviewer that may only read must not
// stop a pull request because it could not run the checks itself. A ticket
// once stalled on exactly that must-fix, after the gate's checks
// had passed.
func TestReviewerKnowsTheChecksPassed(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	if _, err := gate(t, agents, passing()).Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.starts) != 1 {
		t.Fatalf("reviewer started %d times, want 1", len(agents.starts))
	}
	r := agents.starts[0]
	for _, want := range []string{"lint", "test", "already passed"} {
		if !strings.Contains(r.Prompt, want) {
			t.Errorf("reviewer prompt lacks %q:\n%s", want, r.Prompt)
		}
	}
	for _, want := range []string{"already ran the repo's checks", "never a must-fix"} {
		if !strings.Contains(r.Brief, want) {
			t.Errorf("reviewer brief lacks %q:\n%s", want, r.Brief)
		}
	}
}
