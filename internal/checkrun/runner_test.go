package checkrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type rig struct {
	st    *store.Store
	runID int64
}

func newRig(t *testing.T) rig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	return rig{st: st, runID: run.ID}
}

// key is the ticket every test here asks about.
const key = "DEV-1"

func (r rig) record(t *testing.T, kind string, v any) int64 {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.st.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: kind, Subject: key, Body: string(b)})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

// event is the recorded event id.
func (r rig) event(t *testing.T, id int64) store.Event {
	t.Helper()
	evs, err := r.st.ListEvents(context.Background(), r.runID, id-1)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 || evs[0].ID != id {
		t.Fatalf("no event %d", id)
	}
	return evs[0]
}

// start runs a runner until the test ends.
func (r rig) start(t *testing.T, cfg Config) {
	t.Helper()
	cfg.RunID = r.runID
	cfg.Poll = cmp.Or(cfg.Poll, 10*time.Millisecond)
	cfg.Flush = cmp.Or(cfg.Flush, 50*time.Millisecond)
	cfg.Grace = cmp.Or(cfg.Grace, 50*time.Millisecond)
	run, err := New(context.Background(), r.st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { run.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
}

// finished waits for request id's result.
func (r rig) finished(t *testing.T, id int64) Result {
	t.Helper()
	var res Result
	awaitState(t, fmt.Sprintf("request %d to finish", id), func() bool {
		var ok bool
		var err error
		if res, ok, err = Finished(context.Background(), r.st, r.runID, key, id); err != nil {
			t.Fatal(err)
		}
		return ok
	})
	return res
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

func (r rig) kinds(t *testing.T) []string {
	t.Helper()
	evs, err := r.st.ListSubjectEvents(context.Background(), r.runID, key,
		EventChecks, EventRequested, EventStarted, EventOutput, EventFinished, EventDelivered, sandbox.EventStackCheck)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func hostSet(t *testing.T, checks ...Check) Set {
	t.Helper()
	return Set{Dir: t.TempDir(), Checks: checks, Timeout: time.Minute}
}

var asker = Request{Agent: "builder-DEV-1", By: "builder"}

func ask(check string) Request {
	q := asker
	q.Check = check
	return q
}

// A check runs in the ticket's worktree on afm's side, and what it prints is
// recorded while it runs, so the ticket page shows its progress.
func TestRunnerRunsAHostCheckAndStreamsItsOutput(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "make test", Command: "echo one; sleep 0.4; echo two; pwd"}))
	r.start(t, Config{})
	id := r.record(t, EventRequested, ask("make test"))

	res := r.finished(t, id)
	if !res.Passed || !strings.Contains(res.Output, "one") || !strings.Contains(res.Output, "two") || res.By != "builder" {
		t.Errorf("result = %+v", res)
	}
	kinds := strings.Join(r.kinds(t), " ")
	if !strings.Contains(kinds, EventStarted+" "+EventOutput) || !strings.HasSuffix(kinds, EventFinished) {
		t.Errorf("events = %s, want started, then output while it ran, then finished", kinds)
	}
	evs, _ := r.st.ListSubjectEvents(context.Background(), r.runID, key, EventOutput)
	var first Output
	_ = json.Unmarshal([]byte(evs[0].Body), &first)
	if first.Request != id || !strings.Contains(first.Output, "one") || strings.Contains(first.Output, "two") {
		t.Errorf("first output = %+v, want the first line alone, before the check finished", first)
	}
}

// A process a check leaves running, as a web server, is stopped when the
// check ends, and the check's group is recorded only while it runs
// .
func TestRunnerStopsWhatAHostCheckLeftRunning(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "e2e", Command: "sleep 300 & echo $! > child; echo done; exit 0"})
	r.record(t, EventChecks, set)
	r.start(t, Config{Groups: r.st})
	id := r.record(t, EventRequested, ask("e2e"))

	// The child holds the check's output open; the check still passes when
	// its script ends, well before its timeout.
	res := r.finished(t, id)
	if !res.Passed || !strings.Contains(res.Output, "done") || res.Took > 20*time.Second {
		t.Errorf("result = %+v, want a pass with the script's output, soon after it ended", res)
	}
	b, err := os.ReadFile(filepath.Join(set.Dir, "child")) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	awaitState(t, "the check's child to end", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
	groups, err := r.st.ListCheckGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Errorf("recorded check groups = %+v, want none once the check ended", groups)
	}
}

func TestRunnerFailsWhatItCannotRun(t *testing.T) {
	tests := []struct {
		name string
		set  *Set
		req  Request
		want []string
	}{
		{name: "no record of the ticket's checks", req: ask("make test"), want: []string{"no record of DEV-1's checks"}},
		{name: "an unknown check", set: &Set{Checks: []Check{{Name: "make test", Command: "true"}, {Name: "make lint", Command: "true"}}, Timeout: time.Minute},
			req: ask("make build"), want: []string{`no check named "make build"`, "make test, make lint"}},
		{name: "no one-test command", set: &Set{Checks: []Check{{Name: "make test", Command: "true"}}, Timeout: time.Minute},
			req: Request{Test: "TestX", Package: "./a", Agent: "builder-DEV-1", By: "builder"}, want: []string{"no one-test command"}},
		{name: "a failing check", set: &Set{Checks: []Check{{Name: "make test", Command: "echo broken; exit 3"}}, Timeout: time.Minute},
			req: ask("make test"), want: []string{"broken"}},
		{name: "a check past the timeout", set: &Set{Checks: []Check{{Name: "make test", Command: "sleep 5"}}, Timeout: 200 * time.Millisecond},
			req: ask("make test"), want: []string{"timed out after 200ms"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			if tt.set != nil {
				set := *tt.set
				set.Dir = t.TempDir()
				r.record(t, EventChecks, set)
			}
			r.start(t, Config{})
			res := r.finished(t, r.record(t, EventRequested, tt.req))
			if res.Passed {
				t.Fatalf("passed: %+v", res)
			}
			for _, w := range tt.want {
				if !strings.Contains(res.Output, w) {
					t.Errorf("output %q lacks %q", res.Output, w)
				}
			}
		})
	}
}

func TestRunnerFillsTheOneTestCommand(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "make test", Command: "true"})
	set.TestCommand = "echo ran {test} in {package}"
	r.record(t, EventChecks, set)
	r.start(t, Config{})
	res := r.finished(t, r.record(t, EventRequested, Request{Test: "TestLogin", Package: "./auth", Agent: "builder-DEV-1", By: "builder"}))
	if !res.Passed || res.Output != "ran TestLogin in ./auth" || res.Name != "test TestLogin" {
		t.Errorf("result = %+v", res)
	}
}

type fakeDocker struct {
	mu    sync.Mutex
	calls [][]string
}

func (f *fakeDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, args)
	return "ok  ./convoy", nil
}

// An in-stack check runs in the ticket's stack, as the gate runs it.
func TestRunnerRunsAnInStackCheckInTheStack(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "convoy", Command: "go test ./convoy", InStack: true}))
	r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
		ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
	d := &fakeDocker{}
	r.start(t, Config{Docker: d})
	res := r.finished(t, r.record(t, EventRequested, ask("convoy")))
	if !res.Passed || res.Output != "ok  ./convoy" {
		t.Errorf("result = %+v", res)
	}
	if len(d.calls) != 1 || !strings.Contains(strings.Join(d.calls[0], " "), "-p afm1-dev-1") {
		t.Errorf("docker calls = %v", d.calls)
	}
	if !strings.Contains(strings.Join(r.kinds(t), " "), sandbox.EventStackCheck) {
		t.Errorf("no stack check recorded: %v", r.kinds(t))
	}
}

// queueAdmitter admits every check, recording each ask and its end.
type queueAdmitter struct {
	mu    sync.Mutex
	d     *fakeDocker
	asked []string
	early bool
	ended []sandbox.CheckRun
}

func (q *queueAdmitter) AdmitCheck(_ context.Context, key, name string) (func(context.Context, sandbox.CheckRun), error) {
	q.d.mu.Lock()
	ran := len(q.d.calls) > 0
	q.d.mu.Unlock()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked, q.early = append(q.asked, key+" "+name), q.early || ran
	return func(_ context.Context, rc sandbox.CheckRun) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.ended = append(q.ended, rc)
	}, nil
}

// A builder's in-stack run_check waits for the conductor's check queue to
// admit it before it runs, and the queue hears its run.
func TestRunnerWaitsForTheCheckQueueBeforeAnInStackCheck(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "convoy", Command: "go test ./convoy", InStack: true}))
	r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
		ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
	d := &fakeDocker{}
	q := &queueAdmitter{d: d}
	r.start(t, Config{Docker: d, Admit: q})
	res := r.finished(t, r.record(t, EventRequested, ask("convoy")))
	if !res.Passed {
		t.Fatalf("result = %+v", res)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.asked) != 1 || q.asked[0] != "DEV-1 convoy" || q.early || len(q.ended) != 1 || !q.ended[0].Passed {
		t.Errorf("asked = %q, ran early = %v, ended = %+v; want one admission before the check and its run after", q.asked, q.early, q.ended)
	}
	// The wait is recorded, so whoever waits on the result moves its
	// deadline on while the check waits.
	evs, err := r.st.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventQueued)
	if err != nil {
		t.Fatal(err)
	}
	var waits []bool
	for _, e := range evs {
		var qd Queued
		if json.Unmarshal([]byte(e.Body), &qd) == nil && qd.Request == res.Request {
			waits = append(waits, qd.Waiting)
		}
	}
	if !slices.Equal(waits, []bool{true, false}) {
		t.Errorf("queued events = %v, want the wait's start and end", waits)
	}
}

// A request whose check waits in the queue past its timeout is still
// running, so a builder asking again waits on it rather than starting
// another.
func TestPendingCountsAQueueWaitOutOfTheTimeout(t *testing.T) {
	r := newRig(t)
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	id := r.record(t, EventRequested, ask("convoy"))
	r.record(t, EventStarted, Started{Request: id, Name: "convoy", Timeout: time.Minute, At: at})
	r.record(t, EventQueued, Queued{Request: id, Name: "convoy", Waiting: true, At: at})
	r.record(t, EventQueued, Queued{Request: id, Name: "convoy", At: at.Add(10 * time.Minute)})
	for _, tc := range []struct {
		now  time.Duration
		want int64
	}{
		{10*time.Minute + 30*time.Second, id},
		{12 * time.Minute, 0},
	} {
		got, err := Pending(context.Background(), r.st, r.runID, "DEV-1", ask("convoy"), at.Add(tc.now))
		if err != nil || got != tc.want {
			t.Errorf("Pending at +%s = %d, %v; want %d", tc.now, got, err, tc.want)
		}
	}
}

// inboxAfter runs a check, with its asker taking the result if took, and
// returns the asker's inbox once the runner has handed the result over. It
// drives the request through handle, which returns only after the grace
// period and the delivery, so the test waits on the delivery itself rather
// than a sleep. The asker takes the result before the check runs, so the
// grace cannot lapse before the take is recorded on a loaded machine.
func inboxAfter(t *testing.T, took bool) []store.Message {
	t.Helper()
	ctx := context.Background()
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "make test", Command: "echo all good"}))
	run, err := New(ctx, r.st, Config{RunID: r.runID, Grace: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	id := r.record(t, EventRequested, ask("make test"))
	if took {
		r.record(t, EventDelivered, Delivered{Request: id})
	}
	run.handle(ctx, r.event(t, id))
	msgs, err := r.st.Inbox(ctx, r.runID, "builder-DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// A result whose asker stopped waiting, as when its session ended, goes to
// its inbox.
func TestRunnerSendsAResultNobodyTookToTheAskersInbox(t *testing.T) {
	msgs := inboxAfter(t, false)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "make test passed") || !strings.Contains(msgs[0].Body, "all good") {
		t.Errorf("inbox = %+v, want the result", msgs)
	}
}

// A result the asker took does not go to its inbox as well.
func TestRunnerKeepsATakenResultOutOfTheInbox(t *testing.T) {
	if msgs := inboxAfter(t, true); len(msgs) != 0 {
		t.Errorf("inbox = %+v, want nothing", msgs)
	}
}

// A check that writes in the worktree leaves a record of what it wrote, so
// afm keeps it out of the builder's commits.
func TestRunnerRecordsTheFilesACheckWroteInTheWorktree(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "make test", Command: "mkdir -p tests/.logs && echo log > tests/.logs/api.log"})
	gitInit(t, set.Dir)
	r.record(t, EventChecks, set)
	r.start(t, Config{})
	if res := r.finished(t, r.record(t, EventRequested, ask("make test"))); !res.Passed {
		t.Fatalf("result = %+v", res)
	}
	files, err := checkoutput.Written(context.Background(), r.st, r.runID, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "tests/.logs/api.log" {
		t.Errorf("recorded = %+v, want the check's log", files)
	}
}

// A check that waits on a builder's running shell command records which
// and for how long, so a long wait shows in the timeline and the report.
func TestRunnerRecordsAWaitOnABuilderCommand(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "make test", Command: "true"})
	gitInit(t, set.Dir)
	ctx := context.Background()
	if _, err := checkoutput.BeforeCommand(ctx, set.Dir, checkoutput.Command{ID: "builder-DEV-1-toolu_9", Line: "go test ./..."}, nil); err != nil {
		t.Fatal(err)
	}
	r.record(t, EventChecks, set)
	r.start(t, Config{})
	id := r.record(t, EventRequested, ask("make test"))
	time.Sleep(300 * time.Millisecond)
	if _, err := checkoutput.AfterCommand(ctx, set.Dir, "builder-DEV-1-toolu_9"); err != nil {
		t.Fatal(err)
	}
	if res := r.finished(t, id); !res.Passed {
		t.Fatalf("result = %+v", res)
	}
	evs, err := r.st.ListSubjectEvents(ctx, r.runID, key, checkoutput.EventWaited)
	if err != nil {
		t.Fatal(err)
	}
	var w checkoutput.Wait
	if len(evs) == 1 {
		_ = json.Unmarshal([]byte(evs[0].Body), &w)
	}
	if len(evs) != 1 || w.Check != "make test" || w.Ticket != key || w.WaitedMS < 200 ||
		len(w.Commands) != 1 || w.Commands[0].Command != "go test ./..." {
		t.Errorf("check_waited events = %+v, want make test waiting on go test ./...", evs)
	}
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"},
		{"commit", "-q", "--allow-empty", "-m", "base"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}
