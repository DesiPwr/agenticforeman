package scheduler

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Stall causes as a Docker outage left them: the step under
// way comes first, the worktree or stack failure that held the ticket after.
var (
	errCIWorktree = fmt.Errorf("CI failed in test, lint; recreate the worktree: %w",
		fmt.Errorf("sandbox DEV-1: add worktree: exit status 128: %w", sandbox.ErrWorktree))
	errBaseWorktree = fmt.Errorf("base origin/main moved and the pull request conflicts in go.mod; recreate the worktree: %w",
		fmt.Errorf("sandbox DEV-2: fetch base: %w", sandbox.ErrWorktree))
	errStackDown = fmt.Errorf("create sandbox: %w",
		fmt.Errorf("sandbox DEV-3: stack failed twice: health check: %w", sandbox.ErrStack))
	errDockerDown = fmt.Errorf("create sandbox: %w",
		fmt.Errorf("sandbox DEV-4: stack failed twice: health check: %w: %w", sandbox.ErrStack, sandbox.ErrDocker))
	errTurnKilled = fmt.Errorf("build turn: agent DEV-5: %w", runtime.ErrInterrupted)
)

// heldFor is the stall body afm records for cause, kind and all.
func heldFor(cause error, why string) stallBody {
	b := (&stalled{cause: cause, attempt: 1}).body()
	b.Decision = why
	return b
}

func TestHoldKindIsTheCauseNotTheStepUnderWay(t *testing.T) {
	tests := []struct {
		name  string
		cause error
		want  string
	}{
		{name: "CI step, worktree failed", cause: errCIWorktree, want: HoldWorktree},
		{name: "base update, worktree failed", cause: errBaseWorktree, want: HoldWorktree},
		{name: "stack failed", cause: errStackDown, want: HoldStack},
		{name: "docker down", cause: errDockerDown, want: HoldDocker},
		{name: "turn killed", cause: errTurnKilled, want: HoldInterrupted},
		{name: "CI still red, worktree failed too",
			cause: asHold(HoldCI, fmt.Errorf("CI still fails on pull request 7 after 2 fix rounds: test (recreating the worktree failed: %w)", sandbox.ErrWorktree)),
			want:  HoldCI},
		{name: "review rounds spent", cause: asHold(HoldReview, errors.New("alice still asks for changes")), want: HoldReview},
		{name: "builder reported blocked", cause: errors.New("builder reported blocked: needs a schema"), want: HoldBuilder},
		{name: "auth failed", cause: fmt.Errorf("agent stopped: %w", runtime.ErrAuth), want: HoldBuilder},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := holdKind(tt.cause); got != tt.want {
				t.Errorf("holdKind(%v) = %q, want %q", tt.cause, got, tt.want)
			}
			if got := heldFor(tt.cause, "").Kind; got != tt.want {
				t.Errorf("recorded kind = %q, want %q", got, tt.want)
			}
		})
	}
}

// Continuing a run whose tickets are all held for an infrastructure kind
// builds them again, whatever step was under way when it failed.
func TestContinuedRunResumesTicketsHeldForInfrastructure(t *testing.T) {
	t.Parallel()
	keys := []string{"DEV-1", "DEV-2", "DEV-3", "DEV-4", "DEV-5"}
	r := newRig(t, keys...)
	for _, k := range keys {
		r.tracker.state[k] = "In Progress"
	}
	r.stallEvent(t, "DEV-1", EventStalled, heldFor(errCIWorktree, ""))
	r.stallEvent(t, "DEV-1", EventStallHeld, heldFor(errCIWorktree, "the architect held it"))
	r.stallEvent(t, "DEV-2", EventStallHeld, heldFor(errBaseWorktree, "the architect held it"))
	r.stallEvent(t, "DEV-3", EventStallHeld, heldFor(errStackDown, "no builder can fix this"))
	r.stallEvent(t, "DEV-4", EventStalled, heldFor(errDockerDown, ""))
	r.stallEvent(t, "DEV-5", EventStallHeld, heldFor(errTurnKilled, "the architect held it"))
	for _, k := range []string{"DEV-1", "DEV-2", "DEV-3", "DEV-5"} {
		savedBefore(t, r, r.runID, store.Ticket{Key: k, State: StateHeld, Attempts: 1}, "")
	}
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-4", State: StateStalled, Attempts: 1}, "")
	s := r.scheduler(t, len(keys))
	planned(s, keys...)
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, k := range keys {
		if tk := r.ticket(t, k); tk.State != StateDone {
			t.Errorf("%s = %s, want done: afm held it for an infrastructure failure", k, tk.State)
		}
	}
}

// A ticket held for infrastructure but also for an open decision, one held
// for its builder, one for CI that stays red and one whose hold was
// recorded before kinds were, stay held when the run continues.
func TestContinuedRunKeepsTicketsHeldForAPersonOrTheirBuilder(t *testing.T) {
	t.Parallel()
	keys := []string{"DEV-1", "DEV-2", "DEV-3", "DEV-4", "DEV-138"}
	r := newRig(t, keys...)
	d := fileHold(t, r)
	for _, k := range keys {
		r.tracker.state[k] = "In Progress"
	}
	r.stallEvent(t, "DEV-1", EventStallHeld, heldFor(errStackDown, "no builder can fix this"))
	r.stallEvent(t, "DEV-2", EventStallHeld, heldFor(errors.New("builder reported blocked: checks failed"), "needs a person"))
	r.stallEvent(t, "DEV-3", EventStallHeld, heldFor(asHold(HoldCI, errors.New("CI still fails")), "needs a person"))
	r.stallEvent(t, "DEV-4", EventStallHeld, stallBody{Reason: errStackDown.Error(), Attempt: 1, Decision: "no builder can fix this"})
	r.stallEvent(t, "DEV-138", EventStallHeld, heldFor(errStackDown, "no builder can fix this"))
	for _, k := range keys {
		savedBefore(t, r, r.runID, store.Ticket{Key: k, State: StateHeld, Attempts: 1}, "")
	}
	s := r.scheduler(t, len(keys))
	s.d.Decisions = r.store
	planned(s, keys...)
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	cancel()
	_ = finish(t, done)
	for _, req := range r.builder.starts {
		if k := keyOf(req.Dir); k != "DEV-1" {
			t.Errorf("%s started, want it left held", k)
		}
	}
	for _, k := range keys[1:] {
		if tk := r.ticket(t, k); tk.State != StateHeld {
			t.Errorf("%s = %s, want held (decision %d holds DEV-138)", k, tk.State, d.ID)
		}
	}
}
