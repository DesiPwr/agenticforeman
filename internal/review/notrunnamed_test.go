package review

import (
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// Tickets were held on this item, which names no check, though
// every check ran and passed on the head.
const noCheckItem = "check was not run"

// A gate verdict whose only not-run item names no check passes, with the
// pack's skip lists set as a real pack's are and with none, asks nobody, and
// records the item with why it did not hold.
func TestANotRunItemNamingNoCheckDoesNotHold(t *testing.T) {
	for _, tt := range []struct {
		name             string
		maySkip, mustRun []string
	}{
		{"skip lists set", []string{"tickets.py"}, []string{"go test"}},
		{"no skip lists", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(noCheckItem)}}
			var events []Recorded
			out, err := skipGate(t, agents, tt.maySkip, tt.mustRun, &events).Run(t.Context(), in(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !out.Passed || out.Incomplete != "" || len(out.Suggested) != 0 {
				t.Fatalf("outcome = %+v, want a pass with nothing held or suggested", out)
			}
			if len(events) != 1 || events[0].Incomplete != "" || len(events[0].Dropped) != 1 ||
				events[0].Dropped[0] != (Dropped{Item: noCheckItem, Why: droppedNoCheck}) {
				t.Fatalf("recorded = %+v, want the item dropped as naming no check", events)
			}
		})
	}
}

// An item naming a check the gate ran and passed on the reviewed head does
// not hold, and is recorded as dropped.
func TestANotRunItemNamingAPassedCheckDoesNotHold(t *testing.T) {
	item := "the lint check was not run"
	agents := &fakeAgents{t: t, reviews: []string{notRunReply(item)}}
	var events []Recorded
	out, err := skipGate(t, agents, nil, nil, &events).Run(t.Context(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Incomplete != "" || len(events) != 1 || len(events[0].Dropped) != 1 ||
		events[0].Dropped[0] != (Dropped{Item: item, Why: droppedPassed + "lint"}) {
		t.Fatalf("outcome = %+v, recorded %+v; want a pass dropping %q as passed", out, events, item)
	}
}

// One naming a check the gate did not run still holds, and one naming a
// gate_must_run entry holds though that check passed.
func TestANotRunItemNamingACheckStillHolds(t *testing.T) {
	tests := []struct {
		name, item string
		mustRun    []string
	}{
		{"passed, but must run", "the lint check was not run", []string{"lint"}},
		{"not run by the gate", "the e2e check was not run", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := &fakeAgents{t: t, reviews: []string{notRunReply(tt.item)}}
			var events []Recorded
			out, err := skipGate(t, agents, nil, tt.mustRun, &events).Run(t.Context(), in(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || out.Incomplete != tt.item || len(events) != 1 || len(events[0].Dropped) != 0 {
				t.Fatalf("outcome = %+v, recorded %+v; want held for %q", out, events, tt.item)
			}
		})
	}
}

// Only a check that passed on the reviewed head drops an item: one that
// failed there, or passed on another commit, does not.
func TestDropReason(t *testing.T) {
	e2e := []gatenotes.Check{{Name: "in-stack: afm-web-check", Command: "./e2e.sh"}}
	tests := []struct {
		item    string
		passed  []gatenotes.Check
		mustRun []string
		drop    bool
	}{
		{noCheckItem, nil, nil, true},
		{"the checks were not run (no shell)", nil, nil, true},
		{"its marker says PARTIAL", nil, nil, false},
		{"the e2e check was not run", e2e, nil, true},
		{"e2e.sh was not run", e2e, nil, true},
		{"the e2e check was not run", nil, nil, false},
		{"e2e tests on staging were not run", e2e, nil, false},
		{"integration tests (no DB)", e2e, nil, false},
		{"the e2e check was not run", e2e, []string{"e2e"}, false},
		{"not run: make test-integration", nil, nil, false},
		{"skipped: the e2e suite", nil, nil, false},
		{"check was not run: e2e", nil, nil, false},
		{"check was not run: e2e", e2e, nil, true},
		{"check was not run: e2e", []gatenotes.Check{{Name: "lint", Command: "make lint"}}, nil, false},
	}
	for _, tt := range tests {
		if _, drop := dropReason(tt.item, tt.mustRun, tt.passed); drop != tt.drop {
			t.Errorf("dropReason(%q, %v, %v) drops = %v, want %v", tt.item, tt.mustRun, tt.passed, drop, tt.drop)
		}
	}
}

func TestPassedOnTakesOnlyPassesOnTheCommit(t *testing.T) {
	ran := []gatenotes.Ran{
		{Name: "lint", Commit: "abc", Passed: true},
		{Name: "test", Commit: "abc", Passed: false},
		{Name: "e2e", Commit: "old", Passed: true},
		{Name: "unknown", Commit: "", Passed: true},
	}
	got := passedOn(ran, "abc")
	if len(got) != 1 || got[0].Name != "lint" {
		t.Fatalf("passedOn = %+v, want lint only", got)
	}
	if got := passedOn(ran, ""); len(got) != 0 {
		t.Fatalf("passedOn with no commit = %+v, want none", got)
	}
}
