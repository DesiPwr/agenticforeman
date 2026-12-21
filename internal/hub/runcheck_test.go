package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// checks records DEV-1's checks as the conductor does when its build starts.
func (f fixture) checks(t *testing.T, cs ...checkrun.Check) {
	t.Helper()
	body, _ := json.Marshal(checkrun.Set{Dir: t.TempDir(), Checks: cs, Timeout: time.Minute})
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkrun.EventChecks, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// conductor runs the run's check runner, as afm's conductor does, until the
// test ends.
func (f fixture) conductor(t *testing.T) { f.conductorOn(t, f.st) }

// conductorOn is conductor with the runner reading and writing through st.
func (f fixture) conductorOn(t *testing.T, st checkrun.Store) {
	t.Helper()
	r, err := checkrun.New(context.Background(), st, checkrun.Config{RunID: f.run.ID, Poll: 10 * time.Millisecond,
		Flush: 50 * time.Millisecond, Grace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { r.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
}

// waitLimit bounds every wait on state in these tests. It is far above any
// real wait, even under the race detector on a loaded runner, so a passing
// test never comes near it.
const waitLimit = 2 * time.Minute

// awaitState waits until cond holds.
func awaitState(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		// Polls state: the sleep sets how often cond is read, never what
		// the test sees, so it cannot race.
		time.Sleep(10 * time.Millisecond)
	}
}

func (f fixture) builder(t *testing.T) *Server {
	t.Helper()
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	s.checkPoll = 10 * time.Millisecond
	return s
}

func checkResult(t *testing.T, res Result) checkrun.Result {
	t.Helper()
	if res.IsError {
		t.Fatalf("run_check: %s", res.Text())
	}
	var out checkrun.Result
	if err := json.Unmarshal([]byte(res.Text()), &out); err != nil {
		t.Fatalf("result %q: %v", res.Text(), err)
	}
	return out
}

func TestRunCheckRunsTheCheckOnAfmsSideAndWaitsForIt(t *testing.T) {
	f := newFixture(t)
	f.checks(t, checkrun.Check{Name: "make test", Command: "echo started; sleep 0.3; echo PASS"})
	f.conductor(t)

	got := checkResult(t, f.builder(t).Call(context.Background(), "run_check", json.RawMessage(`{"check": "make test"}`)))
	if !got.Passed || !strings.Contains(got.Output, "PASS") || got.By != RoleBuilder {
		t.Errorf("result = %+v", got)
	}
}

// A builder names the one-test command and how many times to run the test,
// and hears how many runs passed.
func TestRunCheckRunsANamedOneTestCommandRepeated(t *testing.T) {
	f := newFixture(t)
	body, _ := json.Marshal(checkrun.Set{Dir: t.TempDir(), TestCommand: "echo go {test} {package}",
		TestCommands: map[string]string{"e2e": "echo e2e {test} {package}"}, Timeout: time.Minute})
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkrun.EventChecks, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	f.conductor(t)
	got := checkResult(t, f.builder(t).Call(context.Background(), "run_check",
		json.RawMessage(`{"test": "feature_31", "package": "e2e/f.spec.ts", "test_command": "e2e", "repeat": 3}`)))
	if !got.Passed || got.Repeat != 3 || got.PassedRuns != 3 || !strings.Contains(got.Output, "3 of 3 runs passed") ||
		!strings.Contains(got.Output, "e2e feature_31") {
		t.Errorf("result = %+v, want three passing runs of the e2e command", got)
	}
}

// turnEndsMidCheck starts a check, with the conductor's runner on st, and
// ends the builder's turn once the check has started. The check runs until
// the returned func opens its gate, so it outlasts the turn however slowly
// the conductor starts it or the turn ends.
func turnEndsMidCheck(t *testing.T, f fixture, st checkrun.Store) (open func()) {
	t.Helper()
	gate := filepath.Join(t.TempDir(), "gate")
	f.checks(t, checkrun.Check{Name: "make test",
		Command: "while [ ! -e '" + gate + "' ]; do sleep 0.01; done; echo 69%; echo 100% PASS"})
	f.conductorOn(t, st)
	b := f.builder(t)
	turn, end := context.WithCancel(context.Background())
	defer end()
	done := make(chan Result, 1)
	go func() { done <- b.Call(turn, "run_check", json.RawMessage(`{"check": "make test"}`)) }()
	awaitState(t, "the check to start", func() bool { return len(f.kindsOf(t, checkrun.EventStarted)) > 0 })
	end()
	if res := <-done; !res.IsError {
		t.Fatalf("the turn ended before the check, yet run_check returned %s", res.Text())
	}
	return func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
}

// The ticket's acceptance test: a check that runs longer than the builder's
// turn goes on after the turn ends, and its result still reaches the
// builder, in its inbox.
func TestACheckLongerThanABuilderTurnReachesItsInbox(t *testing.T) {
	f := newFixture(t)
	turnEndsMidCheck(t, f, f.st)()
	msg := f.awaitInbox(t)
	if !strings.Contains(msg.Body, "make test passed") || !strings.Contains(msg.Body, "100% PASS") {
		t.Errorf("message = %q", msg.Body)
	}
}

// A resumed builder asking again waits on the run already going rather
// than starting another, and takes the result itself.
func TestACheckLongerThanABuilderTurnReachesItWhenItAsksAgain(t *testing.T) {
	f := newFixture(t)
	took, saw := make(chan struct{}), make(chan []store.Event, 1)
	open := turnEndsMidCheck(t, f, heldTake{Store: f.st, took: took, saw: saw})
	b := f.builder(t)
	// The check ends only once the builder waits on it again, so it is
	// still running when the builder asks.
	b.checkWaiting = func(int64) { open() }
	got := checkResult(t, b.Call(context.Background(), "run_check", json.RawMessage(`{"check": "make test"}`)))
	close(took)
	if !got.Passed || !strings.Contains(got.Output, "100% PASS") {
		t.Errorf("result = %+v", got)
	}
	if n := len(f.kindsOf(t, checkrun.EventStarted)); n != 1 {
		t.Errorf("the check started %d times, want once", n)
	}
	var evs []store.Event
	select {
	case evs = <-saw:
	case <-time.After(waitLimit):
		t.Fatal("the runner never looked for whether the builder took the result")
	}
	take := fmt.Sprintf(`{"request":%d}`, got.Request)
	if !slices.ContainsFunc(evs, func(e store.Event) bool { return e.Body == take }) {
		t.Errorf("the runner saw takes %+v, want the builder's of request %d", evs, got.Request)
	}
	if msgs, _ := f.st.Inbox(context.Background(), f.run.ID, "builder-DEV-1"); len(msgs) != 0 {
		t.Errorf("inbox = %+v, want nothing: the builder took the result", msgs)
	}
}

// heldTake is the store as the check runner sees it, with the runner's look
// for whether the asker took a result held until took closes and what it
// read sent on saw. The builder's take then lands before the runner
// decides, however late the grace runs out.
type heldTake struct {
	*store.Store
	took <-chan struct{}
	saw  chan<- []store.Event
}

func (h heldTake) ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error) {
	if !slices.Contains(kinds, checkrun.EventDelivered) {
		return h.Store.ListSubjectEvents(ctx, runID, subject, kinds...) //nolint:wrapcheck // a pass-through
	}
	select {
	case <-h.took:
	case <-ctx.Done():
		return nil, ctx.Err() //nolint:wrapcheck // a pass-through
	}
	evs, err := h.Store.ListSubjectEvents(ctx, runID, subject, kinds...)
	select {
	case h.saw <- evs:
	default:
	}
	return evs, err //nolint:wrapcheck // a pass-through
}

func (f fixture) awaitInbox(t *testing.T) store.Message {
	t.Helper()
	var msgs []store.Message
	awaitState(t, "the result to reach the builder's inbox", func() bool {
		var err error
		if msgs, err = f.st.Inbox(context.Background(), f.run.ID, "builder-DEV-1"); err != nil {
			t.Fatal(err)
		}
		return len(msgs) > 0
	})
	return msgs[0]
}

func (f fixture) kindsOf(t *testing.T, kind string) []store.Event {
	t.Helper()
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-1", kind)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestRunCheckRefuses(t *testing.T) {
	tests := []struct {
		name, role, ticket, args, want string
	}{
		{name: "no ticket", role: RoleBuilder, args: `{"check": "make test"}`, want: "not working on a ticket"},
		{name: "neither a check nor a test", role: RoleBuilder, ticket: "DEV-1", args: `{}`, want: "check, or test and package"},
		{name: "both", role: RoleBuilder, ticket: "DEV-1", args: `{"check": "make test", "test": "TestX", "package": "./a"}`, want: "not both"},
		{name: "a test with no package", role: RoleBuilder, ticket: "DEV-1", args: `{"test": "TestX"}`, want: "check, or test and package"},
		{name: "the reviewer", role: RoleReviewer, ticket: "DEV-1", args: `{"check": "make test"}`, want: "refused"},
		{name: "a one-test command with a check", role: RoleBuilder, ticket: "DEV-1", args: `{"check": "make test", "test_command": "e2e"}`,
			want: "test_command picks the one-test command for a test"},
		{name: "a negative repeat", role: RoleBuilder, ticket: "DEV-1", args: `{"test": "TestX", "package": "./a", "repeat": -1}`,
			want: "repeat must be 1 or more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			res := f.server(t, tt.role, tt.role+"-DEV-1", tt.ticket).Call(context.Background(), "run_check", json.RawMessage(tt.args))
			if !res.IsError || !strings.Contains(res.Text(), tt.want) {
				t.Errorf("run_check = %s, want an error saying %q", res.Text(), tt.want)
			}
			if n := len(f.kindsOf(t, checkrun.EventRequested)); n != 0 {
				t.Errorf("%d requests filed", n)
			}
		})
	}
}

// A request no conductor ever started is not waited on again: once a
// conductor runs checks, asking again runs the check.
func TestRunCheckAsksAfreshAfterARequestNobodyStarted(t *testing.T) {
	f := newFixture(t)
	f.checks(t, checkrun.Check{Name: "make test", Command: "echo ok"})
	s := f.builder(t)
	s.checkStart = 100 * time.Millisecond
	if res := s.Call(context.Background(), "run_check", json.RawMessage(`{"check": "make test"}`)); !res.IsError {
		t.Fatalf("run_check with no conductor = %s", res.Text())
	}
	f.conductor(t)
	// A conductor runs now, so the short wait for a start, which suited a
	// run with none, would race it.
	s.checkStart = waitLimit
	if got := checkResult(t, s.Call(context.Background(), "run_check", json.RawMessage(`{"check": "make test"}`))); !got.Passed {
		t.Errorf("result = %+v", got)
	}
}

// With no conductor running checks, the builder hears so rather than
// waiting out its turn.
func TestRunCheckSaysWhenNoConductorStartsIt(t *testing.T) {
	f := newFixture(t)
	s := f.builder(t)
	s.checkStart = 100 * time.Millisecond
	res := s.Call(context.Background(), "run_check", json.RawMessage(`{"check": "make test"}`))
	if !res.IsError || !strings.Contains(res.Text(), "did not start") {
		t.Errorf("run_check = %s", res.Text())
	}
}

// A check waiting in the conductor's queue for room on its machine has not
// used any of its timeout: run_check waits out the queue however long it
// takes, then the check's own timeout.
func TestRunCheckWaitsOutTheCheckQueueBeyondTheTimeout(t *testing.T) {
	f := newFixture(t)
	f.checks(t, checkrun.Check{Name: "make lint", Command: "true", InStack: true})
	s := f.builder(t)
	s.checkSlack = 50 * time.Millisecond
	asked := make(chan int64, 1)
	s.checkWaiting = func(id int64) { asked <- id }
	var wg sync.WaitGroup
	wg.Go(func() { queuedConductor(t, f, <-asked) })
	got := checkResult(t, s.Call(context.Background(), "run_check", json.RawMessage(`{"check": "make lint"}`)))
	wg.Wait()
	if !got.Passed {
		t.Errorf("result = %+v", got)
	}
}

// queuedConductor plays the conductor for request id: it starts the check
// with a short timeout, holds it in the queue for many timeouts, then
// passes it.
func queuedConductor(t *testing.T, f fixture, id int64) {
	t.Helper()
	ctx := context.Background()
	add := func(kind string, v any) {
		b, _ := json.Marshal(v)
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: "DEV-1", Body: string(b)}); err != nil {
			t.Error(err)
		}
	}
	add(checkrun.EventStarted, checkrun.Started{Request: id, Name: "make lint", Timeout: 50 * time.Millisecond, At: time.Now()})
	add(checkrun.EventQueued, checkrun.Queued{Request: id, Name: "make lint", Waiting: true, At: time.Now()})
	// The queue holds the check: the sleep is the wait under test, far past
	// the check's timeout and slack.
	time.Sleep(time.Second)
	add(checkrun.EventQueued, checkrun.Queued{Request: id, Name: "make lint", At: time.Now()})
	add(checkrun.EventFinished, checkrun.Result{Request: id, Name: "make lint", Passed: true, At: time.Now()})
}
