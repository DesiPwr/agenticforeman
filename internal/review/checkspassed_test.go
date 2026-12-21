package review

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The gate says when a round's checks passed, as QA and review begin, so
// a build's step times part the checks from the review. A round
// whose checks fail says nothing: the builder fixes them first.
func TestTheGateSaysWhenItsChecksPassed(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	var passed []bool
	i.ChecksPassed = func(context.Context) {
		_, err := os.Stat(filepath.Join(i.Dir, "fixed"))
		passed = append(passed, err == nil)
	}
	// The first round's check fails; the builder's fix makes it pass.
	agents.onResume = func() { _ = os.WriteFile(filepath.Join(i.Dir, "fixed"), nil, 0o600) }
	checks := []Check{{Name: "verify", Command: "test -f fixed"}}

	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed {
		t.Fatalf("outcome = %+v, want a pass", out)
	}
	if len(passed) != 1 || !passed[0] {
		t.Errorf("ChecksPassed calls = %v, want one, after the checks passed", passed)
	}
}
