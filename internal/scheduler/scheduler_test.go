package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

type rig struct {
	tracker   *fakeTracker
	sandboxes *fakeSandboxes
	builder   *fakeBuilder
	gate      *fakeGate
	shipper   *fakeShipper
	store     *store.Store
	runID     int64
	poll      time.Duration
	leaseIdle time.Duration
	commit    string
	repos     map[string]string
	refs      []reference.Repo
	refRoot   string
	// questionWait is how long a builder's question waits for the architect
	// before it is raised; zero is the default.
	questionWait time.Duration
	// clock is the scheduler's clock; nil is time.Now.
	clock func() time.Time
	// blockerPRs read blockers' pull requests; nil gives the run none.
	blockerPRs *fakeBlockerPRs
	// prFiles lists open pull requests' files; nil gives the run none.
	prFiles *fakePRFiles
	// trackerGrace is how long the run rides out a failing tracker; zero
	// is the default.
	trackerGrace time.Duration
	// placement chooses each ticket's machine; nil gives the run today's.
	placement Placement
	// workers build tickets placed on worker machines; nil gives the run
	// none.
	workers Workers
}

func newRig(t *testing.T, keys ...string) *rig {
	t.Helper()
	st := storetest.Open(t)
	run, err := st.CreateRun(context.Background(), store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	sh := newShipper()
	sh.autoMerge = true
	tr := newTracker(keys...)
	tr.merged = sh.mergedKey
	return &rig{
		tracker: tr, sandboxes: &fakeSandboxes{}, builder: newBuilder(),
		gate: &fakeGate{outcomes: map[string]review.Outcome{}}, shipper: sh, store: st, runID: run.ID,
		poll: 10 * time.Millisecond,
	}
}

// scheduler builds with a fixed builder pool, so tests of anything but the
// ramp-up start every builder at once.
func (r *rig) scheduler(t *testing.T, builders int) *Scheduler {
	t.Helper()
	return r.schedulerWith(t, Pools{Builder: Pool{Min: builders, Max: builders}, QA: Pool{Min: 1, Max: 2},
		Reviewer: Pool{Min: 1, Max: 1}, MaxAgents: builders + 3})
}

func (r *rig) schedulerWith(t *testing.T, pools Pools) *Scheduler {
	t.Helper()
	d := Deps{
		Tracker: r.tracker, Sandboxes: r.sandboxes, Builder: r.builder,
		Gate: r.gate, Shipper: r.shipper, Store: r.store, Surfaces: r.store, Questions: r.store, Builders: r.store,
		Pins: r.store,
	}
	if r.blockerPRs != nil {
		d.BlockerPRs = r.blockerPRs
	}
	if r.prFiles != nil {
		d.PRFiles = r.prFiles
	}
	if r.placement != nil {
		d.Placement = r.placement
	}
	if r.workers != nil {
		d.Workers = r.workers
	}
	s, err := New(d, Config{
		LeaseIdle:       r.leaseIdle,
		RunID:           r.runID,
		Query:           tracker.Query{Team: "DEV", Project: "AgenticForeman 0.1", State: "Todo"},
		Pools:           pools,
		PollInterval:    r.poll,
		InProgressState: "In Progress",
		Base:            "origin/main",
		BuilderArgs:     []string{"--permission-mode", "acceptEdits"},
		Runtime:         "claude-cli",
		CommitShape:     r.commit,
		TicketRepos:     r.repos,
		References:      r.refs,
		ReferenceRoot:   r.refRoot,
		QuestionWait:    r.questionWait,
		Clock:           r.clock,
		TrackerGrace:    r.trackerGrace,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func (r *rig) ticket(t *testing.T, key string) store.Ticket {
	t.Helper()
	tk, err := r.store.GetTicket(context.Background(), r.runID, key)
	if err != nil {
		t.Fatalf("store has no %s: %v", key, err)
	}
	return tk
}

// runAsync starts the scheduler and returns a channel with its result.
func runAsync(ctx context.Context, s *Scheduler) chan error {
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	return done
}

// waitLimit is the guard on a test waiting for something the scheduler
// does: the test waits on the thing itself, and the guard only turns a hang
// into a failure naming what never came. Tests run in parallel under the
// race detector on a shared CI runner, so it is far above any real wait; a
// passing test never comes near it. Every real-time limit in these tests
// derives from it.
const waitLimit = 2 * time.Minute

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		// Polls state: the sleep sets how often cond is read, never what
		// the test sees, so it cannot race.
		time.Sleep(5 * time.Millisecond)
	}
}

// passes waits until the running scheduler has made n more passes of its
// loop, each listing the tracker once. A test that checks something did not
// happen waits for passes, not a fixed time: on a busy machine a fixed time
// may hold no pass at all.
func passes(t *testing.T, r *rig, n int) {
	t.Helper()
	lists := func() int {
		r.tracker.mu.Lock()
		defer r.tracker.mu.Unlock()
		return r.tracker.lists
	}
	from := lists()
	waitFor(t, fmt.Sprintf("%d scheduler passes", n), func() bool { return lists() >= from+n })
}

// waitForTicket waits for a ticket to reach the state and waiting reason, as
// the scheduler saves them a step after the events a test waits on.
func waitForTicket(t *testing.T, r *rig, key, state, waits string) {
	t.Helper()
	var got store.Ticket
	deadline := time.Now().Add(waitLimit)
	for {
		tk, err := r.store.GetTicket(context.Background(), r.runID, key)
		if err == nil && tk.State == state && tk.Waits == waits {
			return
		}
		got = tk
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q waiting %q, want %q waiting %q", key, got.State, got.Waits, state, waits)
		}
		// Polls state, as waitFor does, so it cannot race.
		time.Sleep(5 * time.Millisecond)
	}
}

// started waits for the next builder to start and returns its ticket key.
func started(t *testing.T, r *rig) string {
	t.Helper()
	select {
	case key := <-r.builder.startedCh:
		return key
	case <-time.After(waitLimit):
		t.Fatal("no builder started")
		return ""
	}
}

func finish(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(waitLimit):
		t.Fatal("scheduler did not finish")
		return nil
	}
}

func TestBuildsUpToNAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3", "DEV-4", "DEV-5")
	r.builder.hold = true
	done := runAsync(context.Background(), r.scheduler(t, 3))

	for range 3 {
		started(t, r)
	}
	// With three held, a fourth must not start.
	passes(t, r, 3)
	if n := len(r.builder.startedCh); n != 0 {
		t.Fatalf("%d more builders started while 3 were busy", n)
	}
	close(r.builder.release)

	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.builder.maxSeen != 3 {
		t.Errorf("at most %d builders ran at once, want 3", r.builder.maxSeen)
	}
	for _, key := range []string{"DEV-1", "DEV-2", "DEV-3", "DEV-4", "DEV-5"} {
		tk := r.ticket(t, key)
		if tk.State != StateDone || tk.PR == 0 || tk.Branch == "" {
			t.Errorf("%s = %+v, want done with a branch and a PR", key, tk)
		}
	}
	if len(r.sandboxes.mergedKeys()) != 5 {
		t.Errorf("retired %d worktrees, want 5", len(r.sandboxes.mergedKeys()))
	}
}

// Each ticket is recorded in the repo its plan gives it, and one the plan
// gives none in the run's.
func TestTicketsAreRecordedInTheirRepo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	run, err := r.store.CreateRun(context.Background(), store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID, r.repos = run.ID, map[string]string{"DEV-2": "o/web"}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 2))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for key, want := range map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"} {
		if tk := r.ticket(t, key); tk.Repo != want || tk.State != StateDone {
			t.Errorf("%s = %+v, want done in %s", key, tk, want)
		}
	}
}

func TestTicketReadyMidRunIsPickedUp(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.builder.hold = true
	done := runAsync(context.Background(), r.scheduler(t, 2))

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	r.tracker.add(readyTicket("DEV-2")) // its blocker finished elsewhere
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 picked up mid-run", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.ticket(t, "DEV-2").State != StateDone {
		t.Error("DEV-2 was not built to done")
	}
}

func TestMergeThatUnblocksATicketBuildsIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.poll = time.Hour // the re-check must not wait for a tick
	r.shipper.onMerge = func(key string) {
		if key == "DEV-1" {
			r.tracker.add(readyTicket("DEV-2")) // DEV-2 was blocked by DEV-1
		}
	}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built to done after its blocker merged", got)
	}
}

func TestEndsWithoutWaitingAPollInterval(t *testing.T) {
	t.Parallel()
	for name, keys := range map[string][]string{"nothing ready": nil, "last merge unblocks nothing": {"DEV-1"}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, keys...)
			r.poll = time.Hour
			if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
				t.Fatalf("Run: %v", err)
			}
		})
	}
}

func TestHappyPathDetails(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.tracker.stateOf("DEV-1"); got != "In Progress" {
		t.Errorf("tracker state = %q, want In Progress (ship moves it on; the fake does not)", got)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("builder started %d times", len(r.builder.starts))
	}
	req := r.builder.starts[0]
	if req.Brief == "" || !strings.Contains(req.Prompt, "DEV-1") || !strings.Contains(req.Prompt, "It works") {
		t.Errorf("builder request lacks brief, key or criteria: %+v", req)
	}
	if !slices.Equal(req.Args, []string{"--permission-mode", "acceptEdits"}) {
		t.Errorf("builder args = %q", req.Args)
	}
	// The builder runs as itself, so the runtime gives it the hub and hooks.
	if want := (runtime.Agent{Role: "builder", Name: "builder-DEV-1", Ticket: "DEV-1"}); req.Agent != want {
		t.Errorf("builder agent = %+v, want %+v", req.Agent, want)
	}
	in := r.gate.inputs[0]
	if in.BuilderSession != "sess-DEV-1" || in.Base != "origin/main" || !strings.Contains(in.Criteria, "It works") {
		t.Errorf("gate input = %+v", in)
	}
	sess, err := r.store.GetSession(context.Background(), r.runID, "sess-DEV-1")
	if err != nil || sess.Role != "builder" || sess.TicketKey != "DEV-1" || sess.Runtime != "claude-cli" {
		t.Errorf("session = %+v, %v", sess, err)
	}
	// The sandbox is torn down once the pull request is open, before the merge.
	if want := []string{"ready DEV-1", "merged DEV-1"}; !slices.Equal(r.sandboxes.calls(), want) {
		t.Errorf("sandbox calls = %q, want %q", r.sandboxes.calls(), want)
	}
	if strings.Contains(req.Brief, "Compose project") {
		t.Errorf("brief names a stack the sandbox does not have:\n%s", req.Brief)
	}
	if strings.Contains(req.Brief, "Commit subjects") {
		t.Errorf("brief states a commit shape the pack does not set:\n%s", req.Brief)
	}
}

func TestBriefStatesThePacksCommitShape(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.commit = "type(scope): summary (KEY)"
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"Commit subjects in this repo are shaped `type(scope): summary (KEY)`", "KEY is DEV-1"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
}

func TestBriefListsTheSandboxsServices(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.services = []sandbox.Endpoint{
		{Service: "app", Port: 8080, Host: "localhost:55002"},
		{Service: "db", Port: 5432, Host: "localhost:55001"},
	}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"afm1-dev-1", "no fixed host ports", "- app port 8080: localhost:55002", "- db port 5432: localhost:55001"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
}

// A stack in one namespace publishes nothing, so the builder and QA are
// told to reach it through the hub, never through docker.
func TestBriefSendsInStackTestsThroughTheHub(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.inStack = true
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for who, text := range map[string]string{"builder": r.builder.starts[0].Brief, "QA": r.gate.inputs[0].Stack} {
		for _, want := range []string{"afm1-dev-1", "localhost at its own port", "Nothing is published", "stack_test", "Never run docker"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s's stack text lacks %q:\n%s", who, want, text)
			}
		}
	}
}

// The gate's checks and QA run against the ticket's own stack.
func TestGateRunsInTheTicketsSandbox(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.services = []sandbox.Endpoint{{Service: "app", Port: 8080, Host: "localhost:55002"}}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	in := r.gate.inputs[0]
	if !slices.Equal(in.Env, []string{"COMPOSE_PROJECT_NAME=afm1-dev-1"}) {
		t.Errorf("gate env = %q, want the ticket's Compose project", in.Env)
	}
	if !strings.Contains(in.Stack, "- app port 8080: localhost:55002") {
		t.Errorf("gate stack lacks the service:\n%s", in.Stack)
	}
}

func TestGateWithNoStackGetsNoStackEnv(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if in := r.gate.inputs[0]; len(in.Env) != 0 || in.Stack != "" {
		t.Errorf("gate input = %+v, want no stack", in)
	}
}

func TestReadyFailureStillWaitsForTheMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.readyErr = errors.New("docker is down")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done after the merge", got)
	}
}

func TestStalls(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(r *rig)
		reason  string
		resumes int
	}{
		{name: "crashes twice", reason: "failed again after a resume: agent failed: boom", resumes: 1, setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{err: errors.New("agent exited without a result: signal: killed")}, {err: errors.New("agent failed: boom")}}
		}},
		{name: "crashes before a session", reason: "builder failed", setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{err: errors.New("start agent: exec: no such file"), noSession: true}}
		}},
		{name: "builder reports blocked", reason: "builder reported blocked", setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{text: "```afm-report\n{\"status\":\"blocked\",\"summary\":\"needs a decision\"}\n```"}}
		}},
		{name: "no report even after a nudge", reason: "no afm-report", resumes: 1, setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{text: "done, I think"}, {text: "still no block"}}
		}},
		{name: "time cap twice", reason: "time cap", resumes: 1, setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{err: runtime.ErrTimeCap}, {err: runtime.ErrTimeCap}}
		}},
		{name: "review stalls", reason: "Review stalled", setup: func(r *rig) {
			r.gate.outcomes["DEV-1"] = review.Outcome{Rounds: 2, Findings: []review.Finding{{Severity: review.MustFix, File: "a.go", Summary: "nil map"}}}
		}},
		{name: "QA stalls", reason: "criterion 2: empty list returns 500", setup: func(r *rig) {
			r.gate.outcomes["DEV-1"] = review.Outcome{Rounds: 2, QAFindings: []review.Finding{
				{Severity: review.MustFix, File: "api.go", Line: 9, Summary: "criterion 2: empty list returns 500"},
			}}
		}},
		{name: "blocking message unhandled", reason: "message 4 from architect: rename the field", setup: func(r *rig) {
			r.builder.scripts["DEV-1"] = []turn{{err: fmt.Errorf("%w: message 4 from architect: rename the field", runtime.ErrBlockingUnhandled)}}
		}},
		{name: "publish fails", reason: "push rejected", setup: func(r *rig) {
			r.shipper.publishErr["DEV-1"] = errors.New("push rejected")
		}},
		{name: "stack fails its health check", reason: "stack failed twice", setup: func(r *rig) {
			r.sandboxes.createErr = errors.New("sandbox DEV-1: stack failed twice: health check: unhealthy")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			tt.setup(r)
			if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			assertStalled(t, r, tt.reason, tt.resumes, tt.name == "publish fails")
		})
	}
}

// assertStalled checks DEV-1 stalled with a recovery ref and a comment naming
// reason, after resumes builder resumes, and got no PR unless publishing was
// the step that failed.
func assertStalled(t *testing.T, r *rig, reason string, resumes int, publishFailed bool) {
	t.Helper()
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("state = %q, want stalled", got)
	}
	if !slices.Equal(r.sandboxes.failedKeys(), []string{"DEV-1"}) {
		t.Errorf("recovery refs for %v, want DEV-1", r.sandboxes.failedKeys())
	}
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) != 1 || !strings.Contains(comments[0], reason) || !strings.Contains(comments[0], "refs/afm/recovery/DEV-1/1") {
		t.Errorf("comments = %q, want one naming %q and the recovery ref", comments, reason)
	}
	if _, ok := r.shipper.prOf("DEV-1"); ok && !publishFailed {
		t.Error("a stalled ticket got a PR")
	}
	if len(r.sandboxes.mergedKeys()) != 0 || len(r.sandboxes.readied()) != 0 {
		t.Errorf("worktrees retired: %v, torn down: %v; want the stalled one kept", r.sandboxes.mergedKeys(), r.sandboxes.readied())
	}
	if len(r.builder.resumes) != resumes {
		t.Errorf("builder resumed %d times, want %d", len(r.builder.resumes), resumes)
	}
}

// A gate review that could not run what it needed holds the ticket for the
// operator as a review hold, with the reason, and never opens a PR.
func TestIncompleteReviewHoldsTheTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.outcomes["DEV-1"] = review.Outcome{Incomplete: "tests were not run"}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertStalled(t, r, "the review gate could not run: tests were not run", 0, false)
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventStalled)
	if err != nil {
		t.Fatal(err)
	}
	if got := stallKind(evs); got != HoldReview {
		t.Errorf("stall kind = %q, want %q", got, HoldReview)
	}
}

func TestOneResumeRecovers(t *testing.T) {
	t.Parallel()
	tests := map[string][]turn{
		"time cap once":  {{err: runtime.ErrTimeCap}, {text: doneReport}},
		"no report once": {{text: "forgot"}, {text: doneReport}},
		"crash once":     {{err: errors.New("agent exited without a result: signal: killed")}, {text: doneReport}},
	}
	for name, script := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			r.builder.scripts["DEV-1"] = script
			if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := r.ticket(t, "DEV-1").State; got != StateDone {
				t.Errorf("state = %q, want done after one resume", got)
			}
			if len(r.builder.resumes) != 1 || r.builder.resumes[0].SessionID != "sess-DEV-1" {
				t.Errorf("resumes = %+v, want one of the builder's session", r.builder.resumes)
			}
		})
	}
}

// A login failure stops the run; a plan usage refusal does not
// (TestAPlanUsageRefusalWaitsAndTheRunGoesOn).
func TestAuthStopsTheRun(t *testing.T) {
	t.Parallel()
	for _, stop := range []error{runtime.ErrAuth} {
		t.Run(stop.Error(), func(t *testing.T) {
			r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
			r.builder.scripts["DEV-1"] = []turn{{err: stop}}
			err := r.scheduler(t, 1).Run(context.Background())
			if !errors.Is(err, stop) {
				t.Fatalf("Run err = %v, want %v", err, stop)
			}
			if len(r.builder.starts) != 1 {
				t.Errorf("started %d builders after the stop, want only the first", len(r.builder.starts))
			}
			// The interrupted ticket goes back to be picked up next time.
			if got := r.tracker.stateOf("DEV-1"); got != "Todo" {
				t.Errorf("DEV-1 tracker state = %q, want Todo", got)
			}
			if got := r.ticket(t, "DEV-1").State; got != StateInterrupted {
				t.Errorf("DEV-1 = %q, want interrupted", got)
			}
		})
	}
}

func TestHeldTicketsAreRecordedNotBuilt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tracker.held = []tracker.Held{{Ticket: tracker.Ticket{Key: "DEV-9", Title: "No criteria"}, Reason: tracker.ReasonNoCriteria}}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-9").State; got != StateHeld {
		t.Errorf("DEV-9 = %q, want held", got)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a held ticket was built")
	}
}

func TestWaitsForTheMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	passes(t, r, 3)
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) while a PR waited for its merge", err)
	default:
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")

	n, _ := r.shipper.prOf("DEV-1")
	r.shipper.mu.Lock()
	r.shipper.merged[n] = true // a person merges
	r.shipper.mu.Unlock()
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done after the merge", got)
	}
}

func TestClosedWithoutMergingKeepsTheWorktree(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-2")
	r.shipper.autoMerge = false
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-2"); return ok })

	n, _ := r.shipper.prOf("DEV-2")
	r.shipper.mu.Lock()
	r.shipper.closed[n] = true // a person closes it without merging
	r.shipper.mu.Unlock()
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateClosed {
		t.Errorf("state = %q, want closed", got)
	}
	if len(r.sandboxes.mergedKeys()) != 0 {
		t.Errorf("Sandboxes.Merged called for %v, want never for a closed PR", r.sandboxes.mergedKeys())
	}
}

func TestCancelStopsCleanly(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.builder.hold = true
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, r.scheduler(t, 1))
	started(t, r)
	cancel()
	if err := finish(t, done); !errors.Is(err, context.Canceled) {
		t.Errorf("Run err = %v, want context.Canceled", err)
	}
}

func TestListFailureWithNothingRunning(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.trackerGrace = 50 * time.Millisecond
	r.tracker.listErr = errors.New("linear down")
	if err := r.scheduler(t, 1).Run(context.Background()); !errors.Is(err, ErrTrackerDown) || !strings.Contains(err.Error(), "linear down") {
		t.Errorf("Run err = %v, want the tracker failure", err)
	}
}

func TestListFailureAfterTheLastMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.trackerGrace = 50 * time.Millisecond
	r.shipper.onMerge = func(string) { r.tracker.failLists(errors.New("linear down")) }
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err == nil || !strings.Contains(err.Error(), "linear down") {
		t.Errorf("Run err = %v, want the tracker failure", err)
	}
}

func TestListFailureAfterAMergeWithAnotherWaiting(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.shipper.onMerge = func(key string) {
		if key == "DEV-1" {
			r.tracker.failLists(errors.New("linear down"))
			return
		}
		r.tracker.failLists(nil) // Linear is back by the time DEV-2 merges
	}
	done := runAsync(context.Background(), r.scheduler(t, 2))
	waitFor(t, "both PRs", func() bool {
		_, ok1 := r.shipper.prOf("DEV-1")
		_, ok2 := r.shipper.prOf("DEV-2")
		return ok1 && ok2
	})
	merge := func(key string) {
		n, _ := r.shipper.prOf(key)
		r.shipper.mu.Lock()
		r.shipper.merged[n] = true
		r.shipper.mu.Unlock()
	}
	merge("DEV-1")
	waitFor(t, "DEV-1 done", func() bool { return r.ticket(t, "DEV-1").State == StateDone })
	passes(t, r, 3)
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) while DEV-2 waited for its merge", err)
	default:
	}
	merge("DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	deps := Deps{Tracker: r.tracker, Sandboxes: r.sandboxes, Builder: r.builder, Gate: r.gate, Shipper: r.shipper, Store: r.store}
	ok := Config{RunID: 1, Query: tracker.Query{State: "Todo"}, Pools: DefaultPools(), PollInterval: time.Second, InProgressState: "In Progress", Base: "origin/main"}
	if _, err := New(deps, ok); err != nil {
		t.Fatalf("New(valid config) = %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"no builders":       func(c *Config) { c.Pools.Builder = Pool{} },
		"no pools":          func(c *Config) { c.Pools = Pools{} },
		"no poll interval":  func(c *Config) { c.PollInterval = 0 },
		"no run":            func(c *Config) { c.RunID = 0 },
		"no ready state":    func(c *Config) { c.Query.State = "" },
		"no progress state": func(c *Config) { c.InProgressState = "" },
		"no base":           func(c *Config) { c.Base = "" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := ok
			mutate(&cfg)
			if _, err := New(deps, cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
}
