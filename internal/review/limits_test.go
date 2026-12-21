package review

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Fewer review rounds, set while a build is in review, stall it at the end
// of the round under way instead of running on.
func TestFewerRoundsSetDuringABuildApplyAtTheNextRound(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaMissed, qaMissed, qaMissed}}
	g := gate(t, agents, passing())
	agents.onResume = func() { g.SetLimits(0, 10*time.Second) }
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Rounds != 1 || len(agents.resumes) != 1 {
		t.Fatalf("outcome %+v after %d resumes, want a stall after the one fix round already taken", out, len(agents.resumes))
	}
}

// A shorter check timeout applies to the next check.
func TestANewCheckTimeoutAppliesToTheNextCheck(t *testing.T) {
	agents := &fakeAgents{t: t}
	g := gate(t, agents, []Check{{Name: "slow", Command: "sleep 5"}})
	g.SetLimits(0, 100*time.Millisecond)
	began := time.Now()
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if time.Since(began) > 4*time.Second || len(out.Failed) != 1 || !strings.Contains(out.Failed[0].Output, "timed out after 100ms") {
		t.Fatalf("outcome %+v; want the check timed out at the new limit", out)
	}
}
