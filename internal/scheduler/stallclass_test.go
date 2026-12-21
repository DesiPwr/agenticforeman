package scheduler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Each stall is labelled setup or code from its evidence: its hold kind
// and its reason. Early real stalls were mostly setup:
// Sonar, the pack's test stack, build-host permissions, a CI migrations
// gate and a base conflict; review findings and criteria were code
func TestClassifyStall(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, kind, reason string
		class, owner       string
	}{
		{"sonar", HoldCI, "CI stayed red: SonarCloud Code Analysis failed: quality gate", StallSetup, "the repo's CI owner"},
		{"the pack's test stack", HoldStack, "prepare: the stack would not come up: postgres exited", StallSetup, "the pack's maintainer"},
		{"build-host permissions", HoldBuilder, "go build: open /var/cache: permission denied", StallSetup, "the operator"},
		{"a CI migrations gate", HoldCI, "CI stayed red: Migrations gate: a migration file was changed", StallSetup, "the repo's CI owner"},
		{"a base conflict", HoldBuilder, "update with the base: merge conflict in api.go the builder could not resolve", StallSetup, "the operator"},
		{"docker", HoldDocker, "docker: cannot connect to the daemon", StallSetup, "the operator"},
		{"review findings", HoldReview, "reviewers still asked for changes: the handler leaks a file", StallCode, "the builder"},
		{"failing tests", HoldCI, "CI stayed red: TestInvoiceTotals: want 1050, got 1049", StallCode, "the builder"},
		{"criteria", HoldPerson, "waits on a person's answer about the criteria", StallCode, "the run's owner"},
		{"a builder that blocked", HoldBuilder, "builder reported blocked: the criteria contradict each other", StallCode, "the builder"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyStall(tt.kind, tt.reason)
			if got.Class != tt.class || got.Owner != tt.owner || got.Fix == "" || got.Cause == "" {
				t.Errorf("ClassifyStall(%s, %q) = %+v, want %s owned by %s, with a cause and a fix", tt.kind, tt.reason, got, tt.class, tt.owner)
			}
		})
	}
}

// The label is kept with the stall, and read back from the newest one.
func TestStallLabelIsKeptWithTheStall(t *testing.T) {
	t.Parallel()
	st := &stalled{cause: asHold(HoldStack, errString("prepare: the stack would not come up"))}
	b, err := json.Marshal(st.body())
	if err != nil {
		t.Fatal(err)
	}
	evs := []store.Event{
		{Kind: EventStalled, Body: `{"reason":"tests fail","label":{"class":"code","owner":"the builder","fix":"x","cause":"y"}}`},
		{Kind: EventStalled, Body: string(b)},
		{Kind: EventStallHeld, Body: `{"decision":"held"}`},
	}
	got, ok := StallLabelOf(evs)
	if !ok || got.Class != StallSetup || !strings.Contains(got.Owner, "pack") {
		t.Errorf("StallLabelOf = %+v, %v; want the newest stall's setup label", got, ok)
	}
	if _, ok := StallLabelOf(nil); ok {
		t.Error("a ticket with no stall has a label")
	}
}

type errString string

func (e errString) Error() string { return string(e) }
