package checkrun

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// startedTimeout is the timeout the check_started event of request id gives.
func (r rig) startedTimeout(t *testing.T, id int64) time.Duration {
	t.Helper()
	evs, err := r.st.ListSubjectEvents(context.Background(), r.runID, key, EventStarted)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		var s Started
		if err := json.Unmarshal([]byte(e.Body), &s); err != nil {
			t.Fatal(err)
		}
		if s.Request == id {
			return s.Timeout
		}
	}
	t.Fatalf("no check_started for request %d", id)
	return 0
}

// A check timeout changed while the run goes on reaches the next check a
// builder asks for, though the ticket's checks were recorded with the old
// one when its build started. Without a current timeout, or with
// none set, the recorded one holds.
func TestRunnerStartsTheNextCheckWithTheRunsCurrentTimeout(t *testing.T) {
	tests := []struct {
		name    string
		current func() time.Duration
		want    time.Duration
	}{
		{name: "changed while the run goes on", current: func() time.Duration { return time.Hour }, want: time.Hour},
		{name: "no current timeout", want: time.Minute},
		{name: "a current timeout of zero", current: func() time.Duration { return 0 }, want: time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.record(t, EventChecks, hostSet(t, Check{Name: "convoy", Command: "go test ./convoy", InStack: true}))
			r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
				ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
			r.start(t, Config{Docker: &fakeDocker{}, Timeout: tt.current})
			id := r.record(t, EventRequested, ask("convoy"))
			r.finished(t, id)
			if got := r.startedTimeout(t, id); got != tt.want {
				t.Errorf("in-stack check started with timeout %s, want %s", got, tt.want)
			}
		})
	}
}

// The current timeout is read for each check, so a change between two
// checks of one build reaches the second.
func TestRunnerReadsTheCurrentTimeoutForEachCheck(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "convoy", Command: "go test ./convoy", InStack: true}))
	r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
		ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
	var current atomic.Int64
	current.Store(int64(30 * time.Minute))
	r.start(t, Config{Docker: &fakeDocker{}, Timeout: func() time.Duration { return time.Duration(current.Load()) }})
	first := r.record(t, EventRequested, ask("convoy"))
	r.finished(t, first)
	current.Store(int64(time.Hour))
	second := r.record(t, EventRequested, ask("convoy"))
	r.finished(t, second)
	if got := r.startedTimeout(t, first); got != 30*time.Minute {
		t.Errorf("first check started with %s, want 30m", got)
	}
	if got := r.startedTimeout(t, second); got != time.Hour {
		t.Errorf("second check started with %s, want 1h", got)
	}
}
