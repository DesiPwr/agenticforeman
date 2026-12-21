package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TryStack reports two steps and passes, or fails before any step with
// f.err, as a try that cannot start does.
func (f *fakeBackend) TryStack(ctx context.Context, o TryOptions, step func(TryStep)) (TryResult, error) {
	if err := f.record("try %s %s keep=%v", o.ProjectName+o.Options.Repo, o.Recipe, o.Keep); err != nil {
		return TryResult{}, err
	}
	if o.Options.Repo == "/slow" {
		step(TryStep{Name: "stack up", Status: StepRunning})
		<-ctx.Done()
		return TryResult{Interrupted: true}, nil
	}
	step(TryStep{Name: "worktree", Status: StepRunning})
	step(TryStep{Name: "worktree", Status: StepPassed, Took: time.Second})
	return TryResult{Passed: true, Project: "afm-try-1", PeakMemory: 512 << 20}, nil
}

func TestTryStackStreamsEachStepThenTheResult(t *testing.T) {
	b := &fakeBackend{}
	a := call(t, newTestServer(t, b), "POST", "/stacks/try", `{"options":{"Repo":"/src/app"},"recipe":"web","keep":true}`)
	if a.code != http.StatusOK || a.contentType != "text/event-stream" {
		t.Fatalf("POST /stacks/try = %d %s %s", a.code, a.contentType, a.body)
	}
	if b.lastCall() != "try /src/app web keep=true" {
		t.Errorf("backend call = %q", b.lastCall())
	}
	for _, want := range []string{"event: step\n", `"name":"worktree","status":"passed"`, "event: done\n", `"passed":true`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("stream lacks %q:\n%s", want, a.body)
		}
	}
}

func TestTryStackRefusedBeforeItStarts(t *testing.T) {
	tests := []struct {
		name, body string
		err        error
		code       int
	}{
		{name: "no repo or project", body: `{}`, code: http.StatusBadRequest},
		{name: "unknown project", body: `{"project":"nope"}`, err: fmt.Errorf("project nope: %w", ErrNotFound), code: http.StatusNotFound},
		{name: "no stack", body: `{"options":{"Repo":"/src/app"}}`, err: fmt.Errorf("no stack: %w", ErrInvalid), code: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if a := call(t, newTestServer(t, &fakeBackend{err: tt.err}), "POST", "/stacks/try", tt.body); a.code != tt.code {
				t.Errorf("POST /stacks/try = %d %s, want %d", a.code, a.body, tt.code)
			}
		})
	}
}

func TestClientTryStackFollowsTheSteps(t *testing.T) {
	c := newTestClient(t, &fakeBackend{}, testToken)
	var steps []string
	res, err := c.TryStack(context.Background(), TryOptions{Options: RunOptions{Repo: "/src/app"}}, func(s TryStep) {
		steps = append(steps, s.Name+" "+s.Status)
	})
	if err != nil {
		t.Fatalf("TryStack: %v", err)
	}
	if !res.Passed || res.PeakMemory != 512<<20 || strings.Join(steps, ",") != "worktree running,worktree passed" {
		t.Errorf("result %+v, steps %q", res, steps)
	}
	if _, err := newTestClient(t, &fakeBackend{err: ErrInvalid}, testToken).TryStack(context.Background(),
		TryOptions{Options: RunOptions{Repo: "/src/app"}}, func(TryStep) {}); !errors.Is(err, ErrInvalid) && err == nil {
		t.Error("a refused try returned no error")
	}
}

// A caller that hangs up, as afm stack try does on Ctrl-C, ends the try's
// context, which is what tears its stack down.
func TestTryStackCallerHangingUpEndsTheTry(t *testing.T) {
	c := newTestClient(t, &fakeBackend{}, testToken)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := c.TryStack(ctx, TryOptions{Options: RunOptions{Repo: "/slow"}}, func(s TryStep) {
		if s.Status == StepRunning {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("TryStack = %v, want cancelled", err)
	}
}
