package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeDocker records the docker calls the hub makes and prints out.
type fakeDocker struct {
	calls [][]string
	out   string
}

func (f *fakeDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	return f.out, nil
}

func (f fixture) stack(t *testing.T, key string, st sandbox.StackStatus) {
	t.Helper()
	body, _ := json.Marshal(st)
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: sandbox.EventStack, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

var upStack = sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1", ComposeFile: "/wt/.compose/afm1-dev-1.json",
	InStack: true, TestCommand: "go -C tests test -run {test} {package}", Timeout: time.Minute}

// holdingQueue admits a check once its docker has seen no call, and hears
// its end.
type holdingQueue struct {
	d     *fakeDocker
	asked []string
	early bool
	ended []sandbox.CheckRun
}

func (q *holdingQueue) AdmitCheck(_ context.Context, key, name string) (func(context.Context, sandbox.CheckRun), error) {
	q.asked, q.early = append(q.asked, key+" "+name), len(q.d.calls) > 0
	return func(_ context.Context, rc sandbox.CheckRun) { q.ended = append(q.ended, rc) }, nil
}

// An agent's one test in the stack, QA's and the reviewer's too, waits in
// the check queue before it runs, and the queue hears its run.
func TestStackTestWaitsForTheCheckQueue(t *testing.T) {
	f := newFixture(t)
	f.stack(t, "DEV-2", upStack)
	d := &fakeDocker{out: "ok"}
	q := &holdingQueue{d: d}
	s := f.server(t, RoleQA, "qa-DEV-2", "DEV-2").WithDocker(d).WithAdmit(q)
	res := s.Call(context.Background(), "stack_test", json.RawMessage(`{"test": "TestLogin", "package": "./convoy"}`))
	if res.IsError {
		t.Fatalf("stack_test: %s", res.Text())
	}
	if len(q.asked) != 1 || q.asked[0] != "DEV-2 test TestLogin" || q.early || len(q.ended) != 1 || !q.ended[0].Passed {
		t.Errorf("asked = %q, ran early = %v, ended = %+v; want the test admitted before it ran and its end heard", q.asked, q.early, q.ended)
	}
}

// The reviewer runs one too, so a pack's review gate reaches the ticket's
// stack as the builder's checks do.
func TestBuilderQAAndReviewerRunOneTestInTheirTicketsStack(t *testing.T) {
	for _, role := range []string{RoleBuilder, RoleQA, RoleReviewer} {
		t.Run(role, func(t *testing.T) { checkStackTest(t, role) })
	}
}

func checkStackTest(t *testing.T, role string) {
	t.Helper()
	f := newFixture(t)
	f.stack(t, "DEV-1", upStack)
	d := &fakeDocker{out: "ok  ./convoy 0.4s"}
	s := f.server(t, role, role+"-DEV-1", "DEV-1").WithDocker(d)

	res := s.Call(context.Background(), "stack_test", json.RawMessage(`{"test": "TestLogin", "package": "./convoy"}`))
	if res.IsError {
		t.Fatalf("stack_test: %s", res.Text())
	}
	var rc sandbox.CheckRun
	if err := json.Unmarshal([]byte(res.Text()), &rc); err != nil {
		t.Fatalf("result %q: %v", res.Text(), err)
	}
	if !rc.Passed || rc.Output != "ok  ./convoy 0.4s" || rc.By != role {
		t.Errorf("result = %+v", rc)
	}
	if len(d.calls) != 1 {
		t.Fatalf("docker calls = %v, want one", d.calls)
	}
	call := strings.Join(d.calls[0], " ")
	for _, want := range []string{"-p afm1-dev-1", "-f /wt/.compose/afm1-dev-1.json", "afm-check sh -c exec 2>&1; go -C tests test -run 'TestLogin' ./convoy"} {
		if !strings.Contains(call, want) {
			t.Errorf("docker call %q lacks %q", call, want)
		}
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-1", sandbox.EventStackCheck)
	if err != nil || len(evs) != 1 {
		t.Fatalf("stack check events = %v, %v; want one", evs, err)
	}
}

func TestStackTestRefuses(t *testing.T) {
	down := upStack
	down.Health = sandbox.HealthStopped
	noRunner := upStack
	noRunner.InStack = false
	noCommand := upStack
	noCommand.TestCommand = ""
	tests := []struct {
		name, role, args string
		stack            *sandbox.StackStatus
	}{
		{name: "no stack yet", role: RoleBuilder, args: `{"test": "TestX", "package": "./a"}`},
		{name: "stack stopped", role: RoleBuilder, args: `{"test": "TestX", "package": "./a"}`, stack: &down},
		{name: "no runner", role: RoleBuilder, args: `{"test": "TestX", "package": "./a"}`, stack: &noRunner},
		{name: "no one-test command", role: RoleQA, args: `{"test": "TestX", "package": "./a"}`, stack: &noCommand},
		{name: "shell in the test", role: RoleQA, args: `{"test": "X'; id; '", "package": "./a"}`, stack: &upStack},
		{name: "the architect", role: RoleArchitect, args: `{"test": "TestX", "package": "./a"}`, stack: &upStack},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.stack != nil {
				f.stack(t, "DEV-1", *tt.stack)
			}
			d := &fakeDocker{}
			res := f.server(t, tt.role, tt.role+"-DEV-1", "DEV-1").WithDocker(d).Call(context.Background(), "stack_test", json.RawMessage(tt.args))
			if !res.IsError {
				t.Errorf("stack_test succeeded: %s", res.Text())
			}
			if len(d.calls) != 0 {
				t.Errorf("docker ran: %v", d.calls)
			}
		})
	}
}
