package review

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// fakeStack answers in-stack checks by command, recording each it runs.
type fakeStack struct {
	results map[string]stackResult
	ran     []string
}

// stackResult is an in-stack check's result as the sandbox gives it: its
// output, whether it passed, its exit status, and whether afm's time limit
// stopped it. err means it could not run.
type stackResult struct {
	out      string
	passed   bool
	exit     int
	timedOut bool
	err      error
}

func (r stackResult) run() sandbox.CheckRun {
	return sandbox.CheckRun{Output: r.out, Passed: r.passed, Exit: r.exit, TimedOut: r.timedOut}
}

func (f *fakeStack) RunInStack(_ context.Context, key, name, command string, timeout time.Duration) (sandbox.CheckRun, error) {
	f.ran = append(f.ran, key+" "+name+": "+command+" in "+timeout.String())
	r := f.results[command]
	return r.run(), r.err
}

func stackGate(t *testing.T, agents *fakeAgents, stack *fakeStack, rounds int) *Gate {
	t.Helper()
	g, err := New(agents, Config{Checks: passing(), MaxRounds: rounds, CheckTimeout: 10 * time.Second,
		StackChecks: []Check{{Name: "integration", Command: "go test ./convoy/..."}}, InStack: stack})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return g
}

func TestInStackChecksRunInTheTicketsStack(t *testing.T) {
	stack := &fakeStack{results: map[string]stackResult{"go test ./convoy/...": {out: "ok", passed: true}}}
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	out, err := stackGate(t, agents, stack, 2).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed {
		t.Fatalf("outcome = %+v, want a pass", out)
	}
	if want := "DEV-26 integration: go test ./convoy/... in 10s"; len(stack.ran) != 1 || stack.ran[0] != want {
		t.Errorf("in-stack runs = %v, want [%s]", stack.ran, want)
	}
	if p := agents.qaStarts[0].Prompt; !strings.Contains(p, "inside the ticket's stack") || !strings.Contains(p, "go test ./convoy/...") {
		t.Errorf("QA was not told about the in-stack check:\n%s", p)
	}
}

func TestAFailedInStackCheckGoesBackToTheBuilder(t *testing.T) {
	for name, res := range map[string]stackResult{
		"fails":         {out: "--- FAIL: TestLogin: dial localhost:9093"},
		"could not run": {err: errors.New("no such service: afm-check")},
	} {
		t.Run(name, func(t *testing.T) { checkInStackFailure(t, res) })
	}
}

// checkInStackFailure has the in-stack check give res every round and
// expects a stall before QA that names it, after one fix round showing it.
func checkInStackFailure(t *testing.T, res stackResult) {
	t.Helper()
	stack := &fakeStack{results: map[string]stackResult{"go test ./convoy/...": res}}
	agents := &fakeAgents{t: t}
	out, err := stackGate(t, agents, stack, 1).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(agents.qaStarts) != 0 {
		t.Fatalf("outcome = %+v with %d QA runs, want a stall before QA", out, len(agents.qaStarts))
	}
	want := res.out
	if res.err != nil {
		want = res.err.Error()
	}
	if len(out.Failed) != 1 || out.Failed[0].Name != "integration" || !strings.Contains(out.Failed[0].Output, want) {
		t.Errorf("Failed = %+v, want integration with %q", out.Failed, want)
	}
	if len(agents.resumes) != 1 || !strings.Contains(agents.resumes[0].Prompt, want) {
		t.Errorf("builder was not shown the in-stack failure: %v", agents.resumes)
	}
}

func TestInStackChecksNeedARunner(t *testing.T) {
	_, err := New(&fakeAgents{t: t}, Config{Checks: passing(), MaxRounds: 1, CheckTimeout: time.Second,
		StackChecks: []Check{{Name: "integration", Command: "go test ./..."}}})
	if err == nil {
		t.Error("New with in-stack checks and no stack to run them in succeeded")
	}
}

// A check timeout set while the run goes on reaches the gate's next
// in-stack check.
func TestANewCheckTimeoutReachesTheNextInStackCheck(t *testing.T) {
	stack := &fakeStack{results: map[string]stackResult{"go test ./convoy/...": {out: "ok", passed: true}}}
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g := stackGate(t, agents, stack, 2)
	g.SetLimits(2, time.Hour)
	if _, err := g.Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if want := "DEV-26 integration: go test ./convoy/... in 1h0m0s"; len(stack.ran) != 1 || stack.ran[0] != want {
		t.Errorf("in-stack runs = %v, want [%s]", stack.ran, want)
	}
}
