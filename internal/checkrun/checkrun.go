// Package checkrun runs a ticket's checks on afm's side for its builder. The
// hub's run_check tool files a request, and the conductor's Runner runs it
// outside the builder's session, so a long test suite outlives the turn that
// asked for it. Requests, output and results are events on the run, with the
// ticket as subject, where the ticket page reads them as they come.
package checkrun

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Event kinds. A checks event's body is a Set, a request's a Request, a
// started one's a Started, an output one's an Output, a finished one's a
// Result, a delivered one's a Delivered and a reused one's a Reused. The
// review gate records its own check runs as started and finished events
// too, with no request and by ByGate.
const (
	EventChecks    = "checks"
	EventRequested = "check_requested"
	EventStarted   = "check_started"
	EventOutput    = "check_output"
	EventFinished  = "check_finished"
	EventDelivered = "check_delivered"
	EventReused    = "check_reused"
)

// ByGate is who the review gate's own check runs and reuses are by.
const ByGate = "gate"

// Check is one of the run's checks. An in-stack one runs in the ticket's
// stack, as the review gate runs it. A local one is a check the repo runs
// only locally or by hand, never on a pull request: the gate does not run
// it, and run_check runs it so its result is recorded for the CI step to
// meet a criterion by.
type Check struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	InStack bool   `json:"in_stack,omitempty"`
	Local   bool   `json:"local,omitempty"`
}

// Set is the conductor's record of a ticket's checks, written as its build
// starts: the worktree they run in, the environment they get, the one-test
// commands and how long one may run. The runner runs from it and from nothing
// the agent says, so an agent picks a check or a one-test command by name and
// never a command. TestCommand is the unnamed one-test command, TestCommands
// the named ones, such as go and e2e for a repo with tests in two
// runners. RepeatMax is the most times one request may run (zero:
// DefaultRepeatMax).
type Set struct {
	Dir          string            `json:"dir"`
	Env          []string          `json:"env,omitempty"`
	Checks       []Check           `json:"checks"`
	TestCommand  string            `json:"test_command,omitempty"`
	TestCommands map[string]string `json:"test_commands,omitempty"`
	RepeatMax    int               `json:"repeat_max,omitempty"`
	Timeout      time.Duration     `json:"timeout"`
}

// GoTestCommand is afm's default one-test command, which a run takes when
// nobody gives one. It suits a Go module only, so run_check falls back to it
// only in one.
const GoTestCommand = "go test -run {test} {package}"

// DefaultRepeatMax is the most times one request runs when the run sets no
// cap of its own.
const DefaultRepeatMax = 20

// Request asks for one check by name, or one test with a one-test command:
// the one named TestCommand, or the unnamed one when empty. Repeat is how
// many times to run it (zero or one: once). Agent is who asked, By their
// role.
type Request struct {
	Check       string `json:"check,omitempty"`
	Test        string `json:"test,omitempty"`
	Package     string `json:"package,omitempty"`
	TestCommand string `json:"test_command,omitempty"`
	Repeat      int    `json:"repeat,omitempty"`
	Agent       string `json:"agent"`
	By          string `json:"by"`
}

// Same reports whether q asks for what o asks for, as the same agent.
func (q Request) Same(o Request) bool {
	return q.Check == o.Check && q.Test == o.Test && q.Package == o.Package && q.TestCommand == o.TestCommand &&
		max(q.Repeat, 1) == max(o.Repeat, 1) && q.Agent == o.Agent
}

// Started says a request's check began, and how long it may run.
type Started struct {
	Request int64         `json:"request"`
	Name    string        `json:"name"`
	Command string        `json:"command"`
	Timeout time.Duration `json:"timeout"`
	At      time.Time     `json:"at"`
}

// Output is what a running check printed since its last output event.
type Output struct {
	Request int64  `json:"request"`
	Name    string `json:"name"`
	Output  string `json:"output"`
}

// Result is how a request ended: the end of what the check printed, or why
// it could not run. Before and After are the worktree as the check started
// and finished, when it could be read. A repeated request passed
// only when every run did: Repeat is how many times it ran, PassedRuns how
// many passed, Runs each run in order, and Output says how many passed and
// holds the first failure's output.
type Result struct {
	Request    int64             `json:"request"`
	Name       string            `json:"name"`
	Command    string            `json:"command,omitempty"`
	By         string            `json:"by"`
	Passed     bool              `json:"passed"`
	Output     string            `json:"output"`
	Took       time.Duration     `json:"took"`
	At         time.Time         `json:"at"`
	Before     *checkoutput.Tree `json:"before,omitempty"`
	After      *checkoutput.Tree `json:"after,omitempty"`
	Repeat     int               `json:"repeat,omitempty"`
	PassedRuns int               `json:"passed_runs,omitempty"`
	Runs       []Run             `json:"runs,omitempty"`
	// Stack is the ticket's stack an in-stack check ran in, as the gate
	// names it, so a check that prepares the stack is never counted on a
	// stack created since. Empty when unknown.
	Stack string `json:"stack,omitempty"`
}

// Run is one run of a repeated request, as afm recorded it: whether it
// passed, how long it took, the commit it ran on, and whether the worktree
// was clean before it and unchanged by it.
type Run struct {
	Passed bool          `json:"passed"`
	Took   time.Duration `json:"took"`
	Head   string        `json:"head,omitempty"`
	Clean  bool          `json:"clean"`
}

// Unchanged reports whether the worktree was the same clean commit as the
// check started, as it finished and now, so its result still holds. Any
// change while it ran fails it, even one the check wrote itself: a builder
// that stopped waiting may have edited a file the check never built, and
// the two cannot be told apart.
func (r Result) Unchanged(now checkoutput.Tree) bool {
	if r.Before == nil || r.After == nil || !r.Before.Clean() {
		return false
	}
	return r.After.Same(*r.Before) && now.Same(*r.Before)
}

// Reused says the review gate counted an earlier result of a check as its
// own: Request is that result's (zero for one of the gate's own runs), Ran
// who ran it, Head the commit it ran on and Stack the stack it ran in, for
// an in-stack check whose stack afm knew.
type Reused struct {
	Name    string    `json:"name"`
	Request int64     `json:"request"`
	Ran     string    `json:"ran"`
	Head    string    `json:"head"`
	Stack   string    `json:"stack,omitempty"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
}

// Delivered says the asker took a request's result, so it need not go to
// their inbox.
type Delivered struct {
	Request int64 `json:"request"`
}

// Lister reads a run's events about one subject. *store.Store is one.
type Lister interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
}

// Finished is request id's result, and whether it has one yet.
func Finished(ctx context.Context, st Lister, runID int64, key string, id int64) (Result, bool, error) {
	var res Result
	ok, err := find(ctx, st, runID, key, EventFinished, id, &res)
	return res, ok, err
}

// Last is the newest result of the ticket's check name, whoever ran it, and
// whether it has one.
func Last(ctx context.Context, st Lister, runID int64, key, name string) (Result, bool, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventFinished)
	if err != nil {
		return Result{}, false, fmt.Errorf("read check results of %s: %w", key, err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		var res Result
		if json.Unmarshal([]byte(evs[i].Body), &res) == nil && res.Name == name {
			return res, true, nil
		}
	}
	return Result{}, false, nil
}

// StartedOf is request id's start, and whether it has started.
func StartedOf(ctx context.Context, st Lister, runID int64, key string, id int64) (Started, bool, error) {
	var s Started
	ok, err := find(ctx, st, runID, key, EventStarted, id, &s)
	return s, ok, err
}

// find reads the first event of kind about request id into v.
func find(ctx context.Context, st Lister, runID int64, key, kind string, id int64, v any) (bool, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, kind)
	if err != nil {
		return false, fmt.Errorf("read %s events of %s: %w", kind, key, err)
	}
	for _, e := range evs {
		var r struct {
			Request int64 `json:"request"`
		}
		if err := json.Unmarshal([]byte(e.Body), &r); err != nil || r.Request != id {
			continue
		}
		if err := json.Unmarshal([]byte(e.Body), v); err != nil {
			return false, fmt.Errorf("read %s event %d: %w", kind, e.ID, err)
		}
		return true, nil
	}
	return false, nil
}

// Pending is the newest request like q still running at now, so an agent
// asking again, as a resumed builder does, waits on the run already going
// instead of starting another. A request never started, or past its
// timeout, had no conductor to finish it and is not waited on. Zero means
// none.
func Pending(ctx context.Context, st Lister, runID int64, key string, q Request, now time.Time) (int64, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventRequested)
	if err != nil {
		return 0, fmt.Errorf("read check requests of %s: %w", key, err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		var r Request
		if json.Unmarshal([]byte(evs[i].Body), &r) != nil || !r.Same(q) {
			continue
		}
		return running(ctx, st, runID, key, evs[i].ID, now)
	}
	return 0, nil
}

// running is id when that request started and has neither finished nor run
// past its timeout at now, else zero. Its waits in the check queue are no
// part of its timeout.
func running(ctx context.Context, st Lister, runID int64, key string, id int64, now time.Time) (int64, error) {
	s, ok, err := StartedOf(ctx, st, runID, key, id)
	if err != nil || !ok {
		return 0, err
	}
	waited, err := queueWaited(ctx, st, runID, key, id, now)
	if err != nil || now.After(s.At.Add(s.Timeout+waited)) {
		return 0, err
	}
	_, done, err := Finished(ctx, st, runID, key, id)
	if err != nil || done {
		return 0, err
	}
	return id, nil
}
