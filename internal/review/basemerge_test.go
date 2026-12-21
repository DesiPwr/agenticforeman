package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Staging moved while the ticket built, and
// the gate's verify.sh failed only because the branch no longer merged
// cleanly into it. The gate merges a moved base before it runs the checks,
// so they judge the branch as it would merge.
func TestTheGateMergesAMovedBaseBeforeItsChecks(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	merges := 0
	i.MergeBase = func(context.Context) (bool, error) {
		merges++
		if merges > 1 {
			return false, nil
		}
		return true, os.WriteFile(filepath.Join(i.Dir, "merged"), nil, 0o600)
	}
	checks := []Check{{Name: "verify", Command: "test -f merged || { echo 'does not merge cleanly' >&2; exit 1; }"}}

	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 0 || len(agents.resumes) != 0 {
		t.Errorf("outcome = %+v after %d resumes, want a pass with no fix rounds", out, len(agents.resumes))
	}
	if merges == 0 {
		t.Error("the gate ran its checks without merging the moved base first")
	}
}

// A check that fails because the base moved again while it ran is run
// again once the base is merged, without a fix round.
func TestAFailureTheBaseMergeClearsIsNoFixRound(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	calls := 0
	i.MergeBase = func(context.Context) (bool, error) {
		calls++
		// The first call, before the checks, finds the base where it was;
		// it moved while they ran, so the second merges it.
		if calls != 2 {
			return false, nil
		}
		return true, os.WriteFile(filepath.Join(i.Dir, "merged"), nil, 0o600)
	}
	checks := []Check{{Name: "verify", Command: "test -f merged || { echo 'does not merge cleanly' >&2; exit 1; }"}}

	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 0 || len(agents.resumes) != 0 {
		t.Errorf("outcome = %+v after %d resumes, want a pass with no fix rounds", out, len(agents.resumes))
	}
}

// A failure the base merge does not clear goes to the builder as before,
// and a base that keeps moving is merged a bounded number of times.
func TestAFailureTheBaseMergeDoesNotClearIsAFixRound(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t}
	calls := 0
	i.MergeBase = func(context.Context) (bool, error) {
		calls++
		return true, nil
	}
	checks := []Check{{Name: "verify", Command: "echo broke >&2; exit 1"}}

	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || len(agents.resumes) != 2 {
		t.Errorf("outcome = %+v after %d resumes, want a stall after 2 fix rounds", out, len(agents.resumes))
	}
	if calls > 3*(maxBaseMerges+1) {
		t.Errorf("merged the base %d times, want at most %d a round", calls, maxBaseMerges+1)
	}
}

// A base merge that fails, as one whose conflicts the builder left, ends
// the gate with that error.
func TestABaseMergeThatFailsStopsTheGate(t *testing.T) {
	i := in(t)
	agents := &fakeAgents{t: t}
	i.MergeBase = func(context.Context) (bool, error) { return false, errors.New("conflicts left in a.go") }
	_, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err == nil || !strings.Contains(err.Error(), "conflicts left in a.go") {
		t.Fatalf("Run error = %v, want the merge's", err)
	}
	if len(agents.resumes) != 0 {
		t.Errorf("builder resumed %d times, want none", len(agents.resumes))
	}
}
