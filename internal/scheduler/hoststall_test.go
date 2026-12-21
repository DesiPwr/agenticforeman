package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// Gate outcomes a build of DEV-1 can end with: passed, stalled on checks
// that failed for a host-side cause, on a test failure, or on a mix.
func hostFailed(host string) review.Outcome {
	return review.Outcome{Failed: []review.CheckResult{{Name: "integration", Output: "it did not finish", Host: host}}}
}

var (
	gatePassed  = review.Outcome{Passed: true}
	testsFailed = review.Outcome{Rounds: 1, Failed: []review.CheckResult{{Name: "unit", Output: "--- FAIL: TestLogin"}}}
	mixFailed   = review.Outcome{Rounds: 1, Failed: []review.CheckResult{
		{Name: "integration", Output: "timed out after 20m0s", Host: review.HostTimedOut},
		{Name: "unit", Output: "--- FAIL: TestLogin"},
	}}
)

// TestHostSideStallsAreRetriedWithoutTheirOneRetry: a stall of checks that
// all failed for a host-side cause is retried by afm, at most 3 times a
// plan, and leaves the ticket's one retry for a stall of its own code; a
// stall with any check that failed on its tests keeps the once-a-plan rule.
func TestHostSideStallsAreRetriedWithoutTheirOneRetry(t *testing.T) {
	t.Parallel()
	tests := []hostStallCase{
		{
			name: "timed out, then passes", outcomes: []review.Outcome{hostFailed(review.HostTimedOut), gatePassed},
			state: StateDone, events: []string{EventStalled, EventStallRetry},
		},
		{
			name: "killed by a signal, then passes", outcomes: []review.Outcome{hostFailed(review.HostKilled), gatePassed},
			state: StateDone, events: []string{EventStalled, EventStallRetry},
		},
		{
			name: "exit 137, then passes", outcomes: []review.Outcome{hostFailed(review.HostExit137), gatePassed},
			state: StateDone, events: []string{EventStalled, EventStallRetry},
		},
		{
			name: "setup failed, then passes", outcomes: []review.Outcome{hostFailed(review.HostSetup), gatePassed},
			state: StateDone, events: []string{EventStalled, EventStallRetry},
		},
		{
			name:      "a host-side stall leaves the one retry for a code stall",
			outcomes:  []review.Outcome{hostFailed(review.HostTimedOut), testsFailed, gatePassed},
			decisions: []string{plan.StallRetry},
			state:     StateDone, asked: 1, retried: true,
			events: []string{EventStalled, EventStallRetry, EventStalled, EventStallAsked, EventStallRetry},
		},
		{
			name: "held after its third host-side retry", outcomes: []review.Outcome{hostFailed(review.HostExit137)},
			state: StateHeld, held: review.HostExit137, notHeld: "retried once a plan",
			events: []string{
				EventStalled, EventStallRetry, EventStalled, EventStallRetry, EventStalled, EventStallRetry,
				EventStalled, EventStallHeld,
			},
		},
		{
			name: "a real test failure keeps the once-a-plan rule", outcomes: []review.Outcome{testsFailed},
			decisions: []string{plan.StallRetry, plan.StallRetry},
			state:     StateHeld, asked: 1, held: "retried once a plan", retried: true,
			events: []string{EventStalled, EventStallAsked, EventStallRetry, EventStalled, EventStallHeld},
		},
		{
			name: "a mix of host-side and real keeps the once-a-plan rule", outcomes: []review.Outcome{mixFailed},
			decisions: []string{plan.StallRetry, plan.StallRetry},
			state:     StateHeld, asked: 1, held: "retried once a plan", retried: true,
			events: []string{EventStalled, EventStallAsked, EventStallRetry, EventStalled, EventStallHeld},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkHostStall(t, tt)
		})
	}
}

// hostStallCase is a run of DEV-1 whose gate gives outcomes in turn, the
// last from then on, and whose architect decides its stalls in turn.
// state is where DEV-1 ends; events its stall events; asked how often the
// architect was asked; held what its hold names, and notHeld what it must
// not; retried is TicketRetried at the end.
type hostStallCase struct {
	name      string
	outcomes  []review.Outcome
	decisions []string
	state     string
	events    []string
	asked     int
	held      string
	notHeld   string
	retried   bool
}

func checkHostStall(t *testing.T, tt hostStallCase) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.gate.judge = func(_ review.Input, run int) review.Outcome {
		return tt.outcomes[min(run, len(tt.outcomes))-1]
	}
	a := &fakeArchitect{stallDecisions: slices.Clone(tt.decisions)}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != tt.state {
		t.Errorf("state = %q, want %q", tk.State, tt.state)
	}
	if got := stallKinds(t, r); !slices.Equal(got, tt.events) {
		t.Errorf("stall events = %v, want %v", got, tt.events)
	}
	if n := len(a.stallsSeen()); n != tt.asked {
		t.Errorf("architect asked %d times, want %d", n, tt.asked)
	}
	retried, err := r.store.TicketRetried(context.Background(), r.runID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if retried != tt.retried {
		t.Errorf("TicketRetried = %v, want %v", retried, tt.retried)
	}
	if tt.held == "" {
		return
	}
	assertHeldComment(t, r, tt.held)
	if _, why := r.stallState(t); tt.notHeld != "" && strings.Contains(why, tt.notHeld) {
		t.Errorf("hold reason %q names %q", why, tt.notHeld)
	}
}

// TestHostRetryEventsNameTheCauseAndCount: each stall_retry afm records
// for a host-side stall names its cause and which retry of the plan it is.
func TestHostRetryEventsNameTheCauseAndCount(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.judge = func(review.Input, int) review.Outcome { return hostFailed(review.HostTimedOut) }
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, &fakeArchitect{}))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventStallRetry)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != maxHostRetries {
		t.Fatalf("%d stall_retry events, want %d", len(evs), maxHostRetries)
	}
	if b := r.builder.starts[1].Brief; !strings.Contains(b, "stalled on the build host, not on its code: "+review.HostTimedOut) {
		t.Errorf("a host retry's brief does not say the host stalled it:\n%s", b)
	}
	for i, e := range evs {
		var b stallBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%d of %d", i+1, maxHostRetries)
		if b.Host != review.HostTimedOut || b.HostRetry != i+1 || !strings.Contains(b.Decision, review.HostTimedOut) ||
			!strings.Contains(b.Decision, want) {
			t.Errorf("stall_retry %d = %+v, want host %q, count %d and a decision naming both", i+1, b, review.HostTimedOut, i+1)
		}
	}
}

// TestHostCause reads a stall's host-side cause from its error.
func TestHostCause(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"checks timed out", hostStall{cause: review.HostTimedOut, report: "Review stalled"}, review.HostTimedOut},
		{"wrapped", fmt.Errorf("build: %w", hostStall{cause: review.HostKilled}), review.HostKilled},
		{"the stack's setup failed", fmt.Errorf("start: %w", sandbox.ErrStack), review.HostSetup},
		{"a test failure", errors.New("Review stalled after 1 fix rounds"), ""},
		{"no error", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hostCause(tt.err); got != tt.want {
				t.Errorf("hostCause(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}
