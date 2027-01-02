package workerproto

import (
	"strings"
	"testing"
	"time"
)

// workEvery are the work messages, each with every field set, so a field
// lost on the way shows. TestEveryMessageRoundTrips takes them with every.
var workEvery = []Message{
	&HubCall{Lease: "L1", Role: "builder", Line: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
	&PushRequest{Lease: "L1", Ticket: "DEV-1", Branch: "afm/dev-1"},
	&HookCall{Lease: "L1", Role: "qa", Event: "pre-tool-use", Root: "/w/dev-1", Input: `{"tool_name":"Bash"}`,
		Facts: []byte(`{"running":"make test"}`), TestCommand: "go test -run {test} {package}",
		GateCommands: []string{"go test *"}, Granted: []string{"make test"}},
}

// The work messages keep every field they had and carry
// the new ones across.
func TestWorkMessagesCarryTheirNewFields(t *testing.T) {
	t.Parallel()
	for _, m := range []Message{
		&WorkRequest{Machine: "ann-mbp", Slots: 1, Repos: []string{"acme/web"}, Connectors: []string{"postgres-stage"}},
		&WorkGrant{
			Lease: "L1", Run: 7, Ticket: Ticket{Key: "DEV-1", Title: "T", Criteria: []string{"c"}}, Brief: "b",
			Plan: PlanPart{Repo: "acme/web", Base: "main", Branch: "afm/dev-1"}, Task: TaskReview, Remote: "/tmp/remote.git",
			Role: "builder", Checks: []CheckSpec{{Name: "make test", Command: "make test"}, {Name: "make e2e", Command: "make e2e", Local: true}},
			Gate:           GateSpec{Here: true, MaxRounds: 2, CheckTimeout: 10 * time.Minute, Connectors: []string{"postgres-stage"}},
			BuilderSession: "s1",
			Stack: &StackSpec{Files: []string{"compose.yml"}, SetupService: "app", Setup: []string{"sh", "-c", "make migrate"},
				RunnerImage: "afm-runner:1", RunnerEgress: true, TestCommand: "go test -run {test} {package}", Checks: []string{"make itest"}},
			Hooks: HookSpec{TestCommand: "go test -run {test} {package}", GateCommands: []string{"go test *"},
				BuilderConnectors: []string{"linear"}},
		},
		&EventReport{Lease: "L1", Ticket: "DEV-1", At: at, Event: "agent_text", Detail: `{"text":"hi"}`, Session: "s1"},
	} {
		t.Run(string(m.Kind()), func(t *testing.T) {
			t.Parallel()
			roundTrip(t, m)
		})
	}
}

// A worker built before the work messages changed sends version 1 of a changed message; this
// afm refuses it rather than read it as a different shape.
func TestChangedKindsRaisedTheirVersion(t *testing.T) {
	t.Parallel()
	for _, k := range []Kind{KindWorkRequest, KindWorkGrant, KindEventReport} {
		if Versions[k] < 2 {
			t.Errorf("%s is at version %d; it was changed, so it must be 2 or more", k, Versions[k])
		}
	}
	_, err := Decode([]byte(`{"kind":"work_request","version":1,"body":{"machine":"m","slots":1,"repos":[]}}`))
	if err == nil || !strings.Contains(err.Error(), "version 1") {
		t.Errorf("Decode(work_request v1) err = %v; want refused naming version 1", err)
	}
}

// The work request's id was added, so a worker and a conductor on
// either side of it refuse each other's work request by its version rather
// than by an unknown field.
func TestTheWorkRequestIDRaisedItsVersion(t *testing.T) {
	t.Parallel()
	if Versions[KindWorkRequest] < 3 {
		t.Errorf("work_request is at version %d; it was changed, so it must be 3 or more", Versions[KindWorkRequest])
	}
	_, err := Decode([]byte(`{"kind":"work_request","version":2,"body":{"machine":"m","slots":1,"repos":[],"connectors":[]}}`))
	if err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("Decode(work_request v2) err = %v; want refused naming version 2", err)
	}
}

// The grant's builder commands were added, so a machine on either side of
// them refuses the other's grant by its version rather than dropping or
// misreading what it may not run.
func TestTheBuilderSpecRaisedTheGrantsVersion(t *testing.T) {
	t.Parallel()
	_, err := Decode([]byte(`{"kind":"work_grant","version":2,"body":{"lease":"L1"}}`))
	if err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("Decode(work_grant v2) err = %v; want refused naming version 2", err)
	}
}
