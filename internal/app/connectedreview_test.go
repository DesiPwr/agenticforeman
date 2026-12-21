package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/link"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// startCounter is a runtime that does nothing but keep the agents it
// starts.
type startCounter struct {
	mu     sync.Mutex
	agents []agentrt.Agent
}

func (*startCounter) Name() string                       { return "fake" }
func (*startCounter) Capabilities() []agentrt.Capability { return nil }
func (s *startCounter) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return s.Start(ctx, req)
}

func (s *startCounter) Start(_ context.Context, req agentrt.Request) (agentrt.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = append(s.agents, req.Agent)
	return agentrt.Result{}, nil
}

// A connected worker granted a review runs the review gate on the
// branch as pushed: the run's checks run there, one failing stops the gate
// saying so, no builder starts, and the head stays the one pushed.
func TestAConnectedWorkerReviewRunsTheGateOnTheBranchAsPushed(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@x", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		t.Setenv(k, v)
	}
	ctx := context.Background()
	dir := t.TempDir()
	bare, seed := filepath.Join(dir, "api.git"), filepath.Join(dir, "seed")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, dir, "clone", "-q", bare, seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitIn(t, seed, "checkout", "-q", "-b", "afm/dev-484")
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "fix(fleet): built earlier (DEV-484)")
	gitIn(t, seed, "push", "-q", "origin", "afm/dev-484")
	pushed := gitOutput(t, seed, "rev-parse", "HEAD")

	rt := &startCounter{}
	w := &workerBuilder{repos: []link.Repo{{Name: "o/api", Remote: bare}}, warm: filepath.Join(dir, "warm"),
		trees: filepath.Join(dir, "trees"), rt: rt, log: discard()}
	g := workerproto.WorkGrant{Lease: "L1", Task: workerproto.TaskReview, Ticket: workerproto.Ticket{Key: "DEV-484", Title: "Review"},
		Plan:   workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/dev-484"},
		Checks: []workerproto.CheckSpec{{Name: "make test", Command: "exit 3"}}, Gate: workerproto.GateSpec{Here: true, MaxRounds: 2}}
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	out, err := w.review(ctx, tree, g, func(context.Context, string, string) {})
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if out.Passed || !strings.Contains(out.Why, "make test") {
		t.Errorf("review = %+v; want not passed, naming the failing check", out)
	}
	if out.Head != pushed {
		t.Errorf("reviewed head %q; want the branch as pushed, %q", out.Head, pushed)
	}
	for _, a := range rt.agents {
		if a == agentrt.BuilderFor("DEV-484") {
			t.Errorf("a builder started during the review: %v", rt.agents)
		}
	}
}
