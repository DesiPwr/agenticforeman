package review

import (
	"slices"
	"strings"
	"testing"
)

// The not-run items three review rounds held
// on: each a mutation proof the gate could not
// re-run only because it may not edit files.
var editOnlyItems = []string{
	"the second criterion's break-_get_conn-once proof was not reproduced by the reviewer (no file changes allowed in this session)",
	"breaking _get_conn to show criterion 2 (reviewer may not edit files)",
	"the break-_get_conn proof for AC2 was not re-run by the reviewer (no file edits allowed)",
}

// An ordinary check the gate could not run, for a reason other than edits.
const ordinaryNotRun = "the database migration check (the database was out of reach)"

// A not-run item whose only reason is that the gate may not edit files
// neither holds the ticket nor is offered for skipping, so no decision is
// filed: it is recorded as left to the builder's evidence. An ordinary
// unrunnable check beside it still holds, with a suggested entry, which is
// what files afm's gate skip decision.
func TestAnItemNeedingAnEditIsLeftToTheBuildersEvidence(t *testing.T) {
	tests := []struct {
		name    string
		notRun  []string
		maySkip []string
		held    string
	}{
		{"edit only, no pack fields", editOnlyItems, nil, ""},
		{"edit only, pack fields set", editOnlyItems[:1], []string{"tickets.py"}, ""},
		{"beside an ordinary check", []string{editOnlyItems[1], ordinaryNotRun}, []string{"tickets.py"}, ordinaryNotRun},
		{"an ordinary check alone", []string{ordinaryNotRun}, []string{"tickets.py"}, ordinaryNotRun},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, events := runNotRun(t, tt.notRun, tt.maySkip)
			leftToEvidence := slices.DeleteFunc(slices.Clone(tt.notRun), func(s string) bool { return s == ordinaryNotRun })
			if len(leftToEvidence) == 0 {
				leftToEvidence = nil
			}
			if len(events) != 1 || !slices.Equal(events[0].Evidence, leftToEvidence) {
				t.Fatalf("recorded = %+v, want %q left to the builder's evidence", events, leftToEvidence)
			}
			checkHeldOn(t, out, tt.held)
		})
	}
}

// runNotRun runs a gate whose one review did not run notRun.
func runNotRun(t *testing.T, notRun, maySkip []string) (Outcome, []Recorded) {
	t.Helper()
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(strings.Join(notRun, "; "))}}
	var events []Recorded
	out, err := skipGate(t, agents, maySkip, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out, events
}

// checkHeldOn checks out passed with nothing to decide when held is empty,
// and otherwise is held on held alone, with the suggestion that files the
// gate skip decision.
func checkHeldOn(t *testing.T, out Outcome, held string) {
	t.Helper()
	if held == "" {
		if !out.Passed || out.Incomplete != "" || len(out.Suggested) != 0 {
			t.Fatalf("outcome = %+v, want a pass with nothing to decide", out)
		}
		return
	}
	want := []SkipSuggestion{{Item: held, Entry: suggestEntry(held)}}
	if out.Passed || out.Incomplete != held || !slices.Equal(out.Suggested, want) {
		t.Fatalf("outcome = %+v, want held on %q with suggestion %+v", out, held, want)
	}
}

// needsEditOnly tells a gap whose only reason is the gate's ban on edits
// from one that names another reason, or none.
func TestNeedsEditOnly(t *testing.T) {
	for _, item := range append(slices.Clone(editOnlyItems),
		"the mutation check needs a file edit, which the reviewer may not make",
		"reverting the fix to see the test fail (may not change any files; see above)") {
		if !needsEditOnly(item) {
			t.Errorf("needsEditOnly(%q) = false, want true", item)
		}
	}
	for _, item := range []string{
		ordinaryNotRun,
		"the round-memory write (no write tool in this session)",
		"integration tests (the database was out of reach, and no file edits allowed)",
		"make lint",
		"tickets.py was refused",
		"the file edits check was not run",
	} {
		if needsEditOnly(item) {
			t.Errorf("needsEditOnly(%q) = true, want false", item)
		}
	}
}

// An item naming a gate_must_run check holds, whatever its reason.
func TestAMustRunItemNeedingAnEditStillHolds(t *testing.T) {
	item := "make test with the guard removed (reviewer may not edit files)"
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
	var events []Recorded
	out, err := skipGate(t, agents, nil, []string{"make test"}, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Incomplete != item || len(events) != 1 || len(events[0].Evidence) != 0 {
		t.Fatalf("outcome = %+v, recorded %+v; want it held on %q", out, events, item)
	}
}

// The gate's brief tells it never to edit files, and to report a check that
// would need an edit as what it read rather than as one it could not run.
func TestGateBriefSaysAnEditCheckIsJudgedByWhatItRead(t *testing.T) {
	for _, want := range []string{"never edit", "break the code", "builder's evidence", "not as a check you could not run"} {
		if !strings.Contains(gateBrief, want) {
			t.Errorf("gate brief does not say %q", want)
		}
	}
}
