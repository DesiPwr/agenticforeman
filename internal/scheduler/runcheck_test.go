package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// The builder is told to run checks and long test runs through afm, and
// that a check it could not see finish is no reason to report blocked.
func TestBuilderBriefSaysToRunChecksThroughAfm(t *testing.T) {
	t.Parallel()
	b := builderBrief(sandbox.Sandbox{Branch: "afm/dev-1", Key: "DEV-1"}, "", nil, nil)
	for _, want := range []string{
		"run_check", "not in your own shell",
		"A check you could not see finish is not a reason to report blocked",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
}

// As a build starts, afm records the ticket's checks where the hub's
// run_check finds them, and names them in the builder's brief.
func TestBuildRecordsTheTicketsChecks(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.services = []sandbox.Endpoint{{Service: "db", Port: 5432, Host: "127.0.0.1:61001"}}
	r.gate.checks = review.CheckList{Checks: []review.Check{{Name: "make test", Command: "make test"}},
		StackChecks: []review.Check{{Name: "convoy", Command: "go test ./convoy"}}, TestCommand: "go test -run {test} {package}", Timeout: time.Minute}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", checkrun.EventChecks)
	if err != nil || len(evs) != 1 {
		t.Fatalf("checks events = %v, %v; want one", evs, err)
	}
	var set checkrun.Set
	if err := json.Unmarshal([]byte(evs[0].Body), &set); err != nil {
		t.Fatal(err)
	}
	want := checkrun.Set{Dir: "/wt/DEV-1", Env: []string{"COMPOSE_PROJECT_NAME=afm1-dev-1"}, TestCommand: "go test -run {test} {package}", Timeout: time.Minute,
		Checks: []checkrun.Check{{Name: "make test", Command: "make test"}, {Name: "convoy", Command: "go test ./convoy", InStack: true}}}
	if g, w := mustJSON(t, set), mustJSON(t, want); g != w {
		t.Errorf("set = %s\nwant  %s", g, w)
	}
	if brief := r.builder.starts[0].Brief; !strings.Contains(brief, "The run's checks are make test, convoy") {
		t.Errorf("brief does not name the checks:\n%s", brief)
	}
}

// A check the repo runs only locally is one run_check runs, so its
// result is recorded, and the brief says a claim in prose does not count.
// The gate does not run it: it is not in the gate's list.
func TestBuildRecordsLocalOnlyChecksForRunCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.checks = review.CheckList{Checks: []review.Check{{Name: "make test", Command: "make test"}}, Timeout: time.Minute}
	s := r.scheduler(t, 1)
	s.cfg.LocalChecks = []string{"make e2e", "make test"}
	if err := s.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", checkrun.EventChecks)
	if err != nil || len(evs) != 1 {
		t.Fatalf("checks events = %v, %v; want one", evs, err)
	}
	var set checkrun.Set
	if err := json.Unmarshal([]byte(evs[0].Body), &set); err != nil {
		t.Fatal(err)
	}
	want := []checkrun.Check{{Name: "make test", Command: "make test"}, {Name: "make e2e", Command: "make e2e", Local: true}}
	if g, w := mustJSON(t, set.Checks), mustJSON(t, want); g != w {
		t.Errorf("checks = %s\nwant     %s", g, w)
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"The run's checks are make test:", "only locally", "make e2e", "A claim in the pull request is not enough"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
}

// The run's named one-test commands and its repeat cap go into
// the record run_check runs from, and the brief names each command and the
// repeat option.
func TestBuildRecordsNamedOneTestCommands(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.checks = review.CheckList{Checks: []review.Check{{Name: "make test", Command: "make test"}},
		TestCommand: "go test -run {test} {package}", Timeout: time.Minute}
	s := r.scheduler(t, 1)
	s.cfg.TestCommands = map[string]string{"e2e": "npx playwright test -g {test} {package}", "go": "go test -run {test} {package}"}
	s.cfg.CheckRepeatMax = 30
	if err := s.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", checkrun.EventChecks)
	if err != nil || len(evs) != 1 {
		t.Fatalf("checks events = %v, %v; want one", evs, err)
	}
	var set checkrun.Set
	if err := json.Unmarshal([]byte(evs[0].Body), &set); err != nil {
		t.Fatal(err)
	}
	if g, w := mustJSON(t, set.TestCommands), mustJSON(t, s.cfg.TestCommands); g != w || set.RepeatMax != 30 {
		t.Errorf("test commands = %s, repeat max %d; want %s and 30", g, set.RepeatMax, w)
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"e2e: npx playwright test -g <test> <package>", "go: go test -run <test> <package>",
		"test_command", "repeat", "at most 30", "go test -run <test> <package> when test_command is empty"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
}

// With no named commands the brief reads as before, with the repeat option.
func TestChecksBriefWithOnlyTheUnnamedCommand(t *testing.T) {
	t.Parallel()
	b := checksBrief(checkrun.Set{Checks: []checkrun.Check{{Name: "make test"}}, TestCommand: "go test -run {test} {package}"})
	for _, want := range []string{"For one test, give run_check the test and its package instead.", "repeat", "at most 20"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "test_command") {
		t.Errorf("brief names test_command with no named commands:\n%s", b)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The ticket's acceptance test: a builder that reports blocked only
// because a check did not finish in its session is not held. afm runs the
// checks itself, at the review gate, and goes on to QA if they pass.
func TestABuilderBlockedOnAnUnfinishedCheckGoesOnToTheGate(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.builder.scripts["DEV-1"] = []turn{{text: "```afm-report\n{\"status\":\"blocked\",\"summary\":\"Built it test-first, but the full " +
		"make test run was killed at 69% when my session ended and I never saw it finish.\"}\n```"}}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done: afm ran the checks and they passed", got)
	}
	if r.gate.runs["DEV-1"] != 1 {
		t.Errorf("gate runs = %d, want 1", r.gate.runs["DEV-1"])
	}
	if _, ok := r.shipper.prOf("DEV-1"); !ok {
		t.Error("no pull request opened")
	}
	evs, _ := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventCheckUnfinished)
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "69%") {
		t.Errorf("events = %v, want one saying afm runs the checks itself", evs)
	}
}

func TestUnfinishedCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		summary string
		want    bool
	}{
		{"make test was killed at 69% when the session ended", true},
		{"the test suite did not finish before my turn ended", true},
		{"ran pytest in the background but never saw it finish", true},
		{"tests didn't complete in my session", true},
		{"the checks are still running", true},
		{"go test timed out in my shell after 10 minutes", true},
		{"needs a decision on the invoice format", false},
		{"make test cannot run: the Makefile has no test target", false},
		{"the criteria contradict each other", false},
		{"blocked until DEV-7 merges its migration", false},
		{"the tests fail and I could not finish the ticket", false},
	}
	for _, tt := range tests {
		if got := unfinishedCheck(tt.summary); got != tt.want {
			t.Errorf("unfinishedCheck(%q) = %v, want %v", tt.summary, got, tt.want)
		}
	}
}
