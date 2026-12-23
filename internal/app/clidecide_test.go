package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// readyOne is a tracker holding one ready ticket until it is moved.
type readyOne struct {
	mu    sync.Mutex
	t     tracker.Ticket
	state string
}

func (o *readyOne) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state != q.State {
		return tracker.ReadySet{}, nil
	}
	return tracker.ReadySet{Ready: []tracker.Ticket{o.t}}, nil
}

func (o *readyOne) Get(context.Context, string) (tracker.Ticket, error) { return o.t, nil }

func (o *readyOne) MoveTo(_ context.Context, _, state string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.state = state
	return nil
}

func (o *readyOne) Comment(context.Context, string, string) error { return nil }

// paperSandboxes are worktrees that exist only by name.
type paperSandboxes struct{}

func (paperSandboxes) Create(_ context.Context, key, title string) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{Key: key, Branch: naming.Shapes{}.BranchName(key, title), Dir: "/wt/" + key}, nil
}

func (p paperSandboxes) CreateFresh(ctx context.Context, key, title, _ string) (sandbox.Sandbox, error) {
	return p.Create(ctx, key, title)
}

func (p paperSandboxes) CreateOn(ctx context.Context, key, _ string) (sandbox.Sandbox, error) {
	return p.Create(ctx, key, key)
}
func (paperSandboxes) Fail(context.Context, sandbox.Sandbox) (string, error) { return "", nil }
func (paperSandboxes) Ready(context.Context, sandbox.Sandbox) error          { return nil }
func (paperSandboxes) Merged(context.Context, sandbox.Sandbox) error         { return nil }
func (paperSandboxes) Changed(context.Context, sandbox.Sandbox, string) (string, error) {
	return "", nil
}

// waitingBuilder is a builder that, once started, waits until its run
// ends, as one waiting on a person's answer does; started says each key.
type waitingBuilder struct{ started chan string }

func (w waitingBuilder) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	w.started <- strings.ToUpper(req.Dir[strings.LastIndex(req.Dir, "/")+1:])
	<-ctx.Done()
	return runtime.Result{}, fmt.Errorf("waiting builder: %w", ctx.Err())
}

func (waitingBuilder) Resume(ctx context.Context, _ runtime.Request) (runtime.Result, error) {
	<-ctx.Done()
	return runtime.Result{}, fmt.Errorf("waiting builder: %w", ctx.Err())
}

// noGate and noShipper are never reached: the builder never reports.
type noGate struct{}

func (noGate) Run(context.Context, review.Input) (review.Outcome, error) {
	return review.Outcome{}, nil
}

type noShipper struct{}

func (noShipper) Publish(context.Context, ship.Ticket, ship.Work) (github.PR, error) {
	return github.PR{}, nil
}
func (noShipper) Poll(context.Context, []ship.Waiting) (ship.Polled, error) {
	return ship.Polled{}, nil
}
func (noShipper) FinishMerge(context.Context, ship.Unmoved) error { return nil }
func (noShipper) RecordNoChange(context.Context, string, *ship.NoChange) error {
	return nil
}

// applyingArchitect applies every answered decision as chosen.
type applyingArchitect struct{}

func (applyingArchitect) DecideContract(context.Context, plan.Proposal) (plan.Ruling, error) {
	return plan.Ruling{}, nil
}
func (applyingArchitect) DecideClaim(context.Context, plan.Claim) (plan.Ruling, error) {
	return plan.Ruling{}, nil
}
func (applyingArchitect) DecideChange(context.Context, plan.ChangeRequest) (plan.Ruling, error) {
	return plan.Ruling{}, nil
}
func (applyingArchitect) DecideStall(context.Context, plan.Stall) (plan.Ruling, error) {
	return plan.Ruling{}, nil
}
func (applyingArchitect) DecideApply(context.Context, plan.Apply) (plan.Applied, error) {
	return plan.Applied{Reason: "as chosen"}, nil
}
func (applyingArchitect) AnswerQuestion(context.Context, plan.BuilderQuestion) (plan.Ruling, error) {
	return plan.Ruling{}, nil
}

// buildingRun starts a run of the fixture's store building key with a real
// scheduler, its builder waiting, and returns the run once the builder has
// started. The run ends with the test.
func buildingRun(t *testing.T, f *backendFixture, key string) store.Run {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "Next", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	b := waitingBuilder{started: make(chan string, 4)}
	tr := &readyOne{state: "Todo", t: tracker.Ticket{ID: "id-" + key, Key: key, Title: "Read CI logs", URL: "https://l/" + key,
		Description: "Do it.\n\n## Acceptance criteria\n\n* It works"}}
	s, err := scheduler.New(scheduler.Deps{Tracker: tr, Sandboxes: paperSandboxes{}, Builder: b, Gate: noGate{}, Shipper: noShipper{},
		Store: f.st, Surfaces: f.st, Questions: f.st, Builders: f.st, Decisions: f.st, Architect: applyingArchitect{}},
		scheduler.Config{RunID: r.ID, Query: tracker.Query{Team: "DEV", Project: "Next", State: "Todo"},
			Pools: scheduler.Pools{Builder: scheduler.Pool{Min: 1, Max: 1}, QA: scheduler.Pool{Min: 1, Max: 2},
				Reviewer: scheduler.Pool{Min: 1, Max: 1}, MaxAgents: 4},
			PollInterval: 10 * time.Millisecond, InProgressState: "In Progress", Base: "origin/main", Runtime: "claude-cli"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case got := <-b.started:
		if got != key {
			t.Fatalf("started %s, want %s", got, key)
		}
	case <-time.After(waitLimit):
		t.Fatalf("%s's builder never started", key)
	}
	return r
}

// afm decide on a decision whose builder is still running, waiting for
// it, delivers the answer to that builder's inbox.
func TestAfmDecideReachesTheWaitingBuildersInbox(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := buildingRun(t, f, "DEV-60")
	d, err := decision.File(ctx, f.st, store.PersonDecision{RunID: r.ID, Asker: "architect",
		Question: "Which CI log sections may DEV-60 read?", Tickets: []string{"DEV-60"}, Hold: []string{"DEV-60"},
		Options: []string{"The failing step's", "None"}, Recommended: 1, Reason: "it needs them to fix CI"})
	if err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runAfm(t, f.b, "decide", fmt.Sprint(d.ID), "1", "read them with pr_section")
	afmSays(t, "decide", code, out, errOut, 0, fmt.Sprintf("Run %d applies it now", r.ID))

	deadline := time.Now().Add(waitLimit)
	for {
		inbox, err := f.st.Inbox(ctx, r.ID, hub.BuilderName("DEV-60"))
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(inbox, func(m store.Message) bool {
			return strings.Contains(m.Body, fmt.Sprintf("decision %d", d.ID)) && strings.Contains(m.Body, "read them with pr_section")
		}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("DEV-60's builder inbox = %+v; want decision %d's answer and its note", inbox, d.ID)
		}
		// Polls the store: the sleep sets how often it is read, not what
		// the test sees.
		time.Sleep(10 * time.Millisecond)
	}
}
