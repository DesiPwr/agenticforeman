package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// packToolArgs are builder flags allowing a pack's builder tool, as the
// app gives the run.
var packToolArgs = []string{"--permission-mode", "dontAsk", "--allowedTools", "mcp__afm,Bash(go *),mcp__stage__query"}

// allows says whether a turn's flags allow tool.
func allows(req runtime.Request, tool string) bool {
	for i := 0; i+1 < len(req.Args); i++ {
		if req.Args[i] == "--allowedTools" && strings.Contains(","+req.Args[i+1]+",", ","+tool+",") {
			return true
		}
	}
	return false
}

// Every builder turn takes the run's builder flags, so a pack's
// builder tool is allowed on each: the first turn, a CI fix round in the
// same session, and a resumed session in a run continued after a stop.
func TestEveryBuilderTurnIsAllowedThePacksBuilderTools(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestA\n    a_test.go:12: want 1, got 2"
	r, _, s := ciRig(t, failedOn("h1", 7, log, "internal/a.go", "internal/a_test.go"), passedOn("h2"))
	s.cfg.BuilderArgs = packToolArgs
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	r.builder.mu.Lock()
	starts, resumes := append([]runtime.Request(nil), r.builder.starts...), append([]runtime.Request(nil), r.builder.resumes...)
	r.builder.mu.Unlock()
	if len(starts) != 1 || !allows(starts[0], "mcp__stage__query") {
		t.Errorf("first turns = %+v, want one allowed the pack's tool", starts)
	}
	if len(resumes) != 1 || !allows(resumes[0], "mcp__stage__query") {
		t.Errorf("CI fix turns = %+v, want one allowed the pack's tool", resumes)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	c := newRig(t, "DEV-1")
	c.sandboxes.kept = true
	c.tracker.state["DEV-1"] = "In Progress"
	savedBefore(t, c, c.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	cs := c.scheduler(t, 1)
	cs.cfg.BuilderArgs = packToolArgs
	if err := finish(t, runAsync(context.Background(), cs)); err != nil {
		t.Fatalf("continued Run: %v", err)
	}
	wantSessionGoneOn(t, c, "sess-1")
	if !allows(c.builder.resumes[0], "mcp__stage__query") {
		t.Errorf("continued run's resumed turn = %+v, want it allowed the pack's tool", c.builder.resumes[0])
	}
}
