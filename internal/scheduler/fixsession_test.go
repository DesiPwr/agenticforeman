package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// gateAgents run the real review gate's turns: the builder's go to the
// rig's fake builder, which here refuses a resume with no session as the
// real runtime does, and the reviewer raises one must-fix, then passes.
type gateAgents struct {
	builder *fakeBuilder
	mu      sync.Mutex
	reviews int
}

func (a *gateAgents) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	switch req.Agent.Role {
	case runtime.BuilderFor("").Role:
		return a.builder.Start(ctx, req)
	case runtime.QAFor("").Role:
		return runtime.Result{Text: "```afm-qa\n{\"findings\": []}\n```"}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reviews++
	findings := "[]"
	if a.reviews == 1 {
		findings = `[{"severity": "must-fix", "file": "main.go", "line": 1, "summary": "nil map write"}]`
	}
	return runtime.Result{Text: "```afm-review\n{\"findings\": " + findings + "}\n```"}, nil
}

func (a *gateAgents) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	if req.SessionID == "" {
		return runtime.Result{}, errors.New("resume: a session id is required")
	}
	return a.builder.Resume(ctx, req)
}

// repoGate is the real gate, run in a real git worktree in place of the
// rig's pretend one. refuseFirst fails its first run before any agent.
type repoGate struct {
	gate        *review.Gate
	dir         string
	refuseFirst bool
	mu          sync.Mutex
	runs        int
}

func (g *repoGate) Run(ctx context.Context, in review.Input) (review.Outcome, error) {
	g.mu.Lock()
	g.runs++
	refused := g.refuseFirst && g.runs == 1
	g.mu.Unlock()
	if refused {
		return review.Outcome{}, errors.New("the gate could not start its QA agent")
	}
	in.Dir = g.dir
	return g.gate.Run(ctx, in)
}

func newRepoGate(t *testing.T, r *rig) *repoGate {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "DEV-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g, err := review.New(&gateAgents{builder: r.builder}, review.Config{
		Checks: []review.Check{{Name: "test", Command: "true"}}, MaxRounds: 2, CheckTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return &repoGate{gate: g, dir: dir}
}

// A retry that goes straight to review has no builder turn of its own; its
// fix round still resumes the builder that raised a ticket request.
func TestAReviewFixRoundAfterATicketRequestResumesTheBuildersSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.builder.onStart = func(key string) {
		if _, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: key,
			Summary: "Tidy the search route", ProposedBy: "builder", Criteria: []string{"The route is tidy"}}); err != nil {
			t.Error(err)
		}
	}
	g := newRepoGate(t, r)
	g.refuseFirst = true
	s := r.brokered(t, 1, &fakeArchitect{stallDecisions: []string{plan.StallRetry}})
	s.d.Gate, s.d.Decisions = g, r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts); n != 1 {
		t.Errorf("%d builders started; want the first alone", n)
	}
	if rs := r.builder.resumes; len(rs) != 1 || rs[0].SessionID != "sess-DEV-1" {
		t.Errorf("fix rounds resumed %+v; want sess-DEV-1 once", rs)
	}
	if got := r.ticket(t, "DEV-1"); got.State != StateDone {
		t.Errorf("DEV-1 = %q (%s); want done", got.State, got.Waits)
	}
}

func TestAFixRoundWithNoRecordedSessionStartsAFreshBuilderBeforeTheRunEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport, noSession: true}}
	fixing, release := make(chan struct{}), make(chan struct{})
	var starts int
	r.builder.onStart = func(string) {
		if starts++; starts == 2 {
			close(fixing)
			<-release
		}
	}
	s := r.scheduler(t, 1)
	s.d.Gate = newRepoGate(t, r)
	done := runAsync(ctx, s)
	select {
	case <-fixing:
	case err := <-done:
		t.Fatalf("run ended before a fresh builder took the findings: %v; DEV-1 = %+v", err, r.ticket(t, "DEV-1"))
	case <-time.After(waitLimit):
		t.Fatal("no fresh builder started")
	}
	select {
	case err := <-done:
		t.Fatalf("run ended during the fix round: %v", err)
	default:
	}
	close(release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	fresh := r.builder.starts[1]
	for _, want := range []string{"nil map write", "DEV-1"} {
		if !strings.Contains(fresh.Prompt, want) {
			t.Errorf("fresh builder's prompt = %q; want %q in it", fresh.Prompt, want)
		}
	}
	if !strings.Contains(fresh.Brief, "afm-report") {
		t.Errorf("fresh builder's brief = %q; want the builder's", fresh.Brief)
	}
	if got := s.builderSessions(ctx, r.runID)["DEV-1"]; got != "sess-DEV-1" {
		t.Errorf("recorded builder session = %q; want the fresh builder's", got)
	}
	if got := r.ticket(t, "DEV-1"); got.State != StateDone {
		t.Errorf("DEV-1 = %q (%s); want done", got.State, got.Waits)
	}
}
