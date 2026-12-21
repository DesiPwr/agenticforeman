package worker

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A worker's stack runs the grant's setup checks as it comes up, and its
// gate runs them as checks that prepare the stack, never reusing their
// result on another stack.
func TestAWorkersStackAndGateKnowItsSetupChecks(t *testing.T) {
	spec := &workerproto.StackSpec{Files: []string{"compose.yml"}, RunnerImage: "afm-runner:1",
		Checks: []string{"make seed", "make itest"}, SetupChecks: []string{"make seed"}}
	if got := stackOf(spec, time.Minute, "").SetupChecks; !slices.Equal(got, []string{"make seed"}) {
		t.Errorf("stack's setup checks = %q, want [make seed]", got)
	}
	want := []review.Check{{Name: "in-stack: make seed", Command: "make seed", PreparesStack: true},
		{Name: "in-stack: make itest", Command: "make itest"}}
	if got := gateStackChecks(spec); !slices.Equal(got, want) {
		t.Errorf("gate's in-stack checks = %+v, want %+v", got, want)
	}
}

// stackLister gives a ticket's stack events as the conductor keeps them.
type stackLister struct{ evs []store.Event }

func (l stackLister) ListSubjectEvents(_ context.Context, _ int64, subject string, kinds ...string) ([]store.Event, error) {
	var out []store.Event
	for _, e := range l.evs {
		if e.Subject == subject && slices.Contains(kinds, e.Kind) {
			out = append(out, e)
		}
	}
	return out, nil
}

// The worker's gate names the ticket's stack from the conductor's record,
// so a stack this machine brought up is not the one another ran on.
func TestAWorkersGateNamesTheTicketsStack(t *testing.T) {
	at := time.Date(2026, 12, 15, 23, 50, 22, 0, time.UTC)
	body := func(project string) string {
		b, err := json.Marshal(sandbox.StackStatus{Project: project, Health: sandbox.HealthHealthy})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	l := stackLister{evs: []store.Event{
		{ID: 4, Kind: sandbox.EventStack, Subject: "DEV-7", Body: body("afm3-dev-7"), CreatedAt: at},
		{ID: 9, Kind: sandbox.EventStack, Subject: "DEV-7", Body: body("wlease123-dev-7"), CreatedAt: at.Add(time.Minute)},
	}}
	if got, want := stackNamer(l, 3)(context.Background(), "DEV-7"), "wlease123-dev-7, up at 2026-12-15T23:51:22Z (event 9)"; got != want {
		t.Errorf("stack = %q, want %q", got, want)
	}
}
