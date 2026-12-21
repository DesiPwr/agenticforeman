package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestARetryIsStored(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.RetriedAt.IsZero() {
		t.Error("the retry was not stored on the ticket")
	}
}

// retriedEarlier records DEV-1 retried in an earlier stopped run, whose
// plan this rig's run builds again when samePlan is set, as a person's
// resume does.
func retriedEarlier(t *testing.T, r *rig, samePlan bool) {
	t.Helper()
	ctx := context.Background()
	earlier, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: store.RunStopped})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: earlier.ID, Key: "DEV-1", State: StateHeld}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.MarkTicketRetried(ctx, earlier.ID, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	if !samePlan {
		return
	}
	if err := r.store.SetRunPlanFrom(ctx, r.runID, earlier.ID); err != nil {
		t.Fatal(err)
	}
}

// DEV-1 was retried in an earlier run of the same plan, which a person's
// resume reruns, so this run's stall is held without asking the architect:
// a ticket is retried once a plan. The reason names the rule and the stall.
func TestAStallAfterARetryInAnEarlierRunOfThePlanIsHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, a := stallRig(t, plan.StallRetry)
	retriedEarlier(t, r, true)
	if err := finish(t, runAsync(ctx, r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(a.stallsSeen()); n != 0 {
		t.Errorf("architect asked %d times, want never: DEV-1 was retried already", n)
	}
	if len(r.builder.starts) != 1 {
		t.Errorf("%d builder sessions, want no retry", len(r.builder.starts))
	}
	assertHeld(t, r, EventStalled, EventStallHeld)
	assertHeldComment(t, r, "retried once a plan")
	assertHeldComment(t, r, "it stalled on: ")
}

// Retried in an earlier plan, then placed in a new one
// after its criteria changed, it gets its one retry again; a second stall in the same plan is held, as the test above shows.
func TestAStallInANewPlanIsRetriedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, a := stallRig(t, plan.StallRetry)
	retriedEarlier(t, r, false)
	if err := finish(t, runAsync(ctx, r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(a.stallsSeen()); n != 1 {
		t.Errorf("architect asked %d times, want once: a new plan gives DEV-1 its retry again", n)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("%d builder sessions, want the first and one retry", len(r.builder.starts))
	}
}

// stopping is DEV-1's rig with a loop a usage cap is stopping, and DEV-1's
// stall.
func stopping(t *testing.T) (*rig, *Scheduler, *loop, *stalled) {
	t.Helper()
	r, a := stallRig(t, plan.StallRetry)
	s := r.brokered(t, 1, a)
	l := newLoop()
	l.stopErr = fmt.Errorf("run stopped by DEV-2: %w", runtime.ErrUsageCap)
	st := &stalled{t: readyTicket("DEV-1"), attempt: 1, cause: errors.New("the store has no query for it"),
		ref: "refs/afm/recovery/DEV-1/1", kept: "worktree /wt/DEV-1"}
	if err := r.store.SaveTicket(context.Background(), store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateStalled}); err != nil {
		t.Fatal(err)
	}
	return r, s, l, st
}

func TestAStallWhileTheRunStopsIsHeldWithThatReason(t *testing.T) {
	t.Parallel()
	r, s, l, st := stopping(t)
	s.onStall(context.Background(), l, st)
	if len(l.stalls) != 0 {
		t.Errorf("stall left for the architect while stopping: %v", l.stalls)
	}
	assertHeld(t, r, EventStalled, EventStallHeld)
	assertHeldComment(t, r, "the run is stopping")
	if state, why := r.stallState(t); state != StallHeld || !strings.Contains(why, "usage") {
		t.Errorf("stall state = %q (%q), want held naming why the run stops", state, why)
	}
}

func TestARetryDecidedWhileTheRunStopsIsHeldNotAnnounced(t *testing.T) {
	t.Parallel()
	r, s, l, st := stopping(t)
	s.stallRuled(context.Background(), l, st, ruled{ruled: plan.Ruling{Decision: plan.StallRetry, Reason: "a fresh try"}})
	if len(l.retries) != 0 {
		t.Errorf("a retry was queued while stopping: %v", l.retries)
	}
	assertHeld(t, r, EventStallHeld)
	for _, c := range r.tracker.commentsOn("DEV-1") {
		if strings.Contains(c, "retrying") {
			t.Errorf("comment %q announces a retry that will not happen", c)
		}
	}
	assertHeldComment(t, r, "the run is stopping")
	if tk := r.ticket(t, "DEV-1"); !tk.RetriedAt.IsZero() {
		t.Error("a retry that never started was stored")
	}
}

// DEV-1's retry waits for DEV-2's slot, and DEV-2 loses its login: the
// run stops with the retry never started, so DEV-1 is held, not left
// waiting.
func TestARetryTheStopKeptFromStartingIsHeld(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	r.tracker.add(readyTicket("DEV-2"))
	r.builder.scripts["DEV-2"] = []turn{{err: runtime.ErrAuth}}
	r.builder.onStart = func(key string) {
		if key == "DEV-2" {
			waitFor(t, "the retry decided", func() bool { return slices.Contains(stallKinds(t, r), EventStallRetry) })
		}
	}
	err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a)))
	if !errors.Is(err, runtime.ErrAuth) {
		t.Fatalf("Run err = %v, want the login failure", err)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("%d builder sessions, want DEV-1's and DEV-2's only", len(r.builder.starts))
	}
	assertHeld(t, r, EventStalled, EventStallAsked, EventStallRetry, EventStallHeld)
	assertHeldComment(t, r, "stopped before the retry could start")
	// The retry never started, so a later run may still retry the ticket.
	if tk := r.ticket(t, "DEV-1"); !tk.RetriedAt.IsZero() {
		t.Error("a retry that never started was stored")
	}
}

func TestRetryBriefWithNoRecoveryRef(t *testing.T) {
	t.Parallel()
	brief := retryBrief(&stalled{cause: errors.New("stuck"), kept: "worktree /wt/DEV-1 (recovery ref failed: disk full)"})
	if !strings.Contains(brief, "No recovery ref was made") || !strings.Contains(brief, "disk full") {
		t.Errorf("brief does not say there is no recovery ref:\n%s", brief)
	}
	if strings.Contains(brief, "recovery ref  ") || strings.Contains(brief, "ref holds") {
		t.Errorf("brief names an empty ref:\n%s", brief)
	}
	if b := retryBrief(&stalled{cause: errors.New("stuck"), ref: "refs/afm/recovery/DEV-1/1"}); !strings.Contains(b, "refs/afm/recovery/DEV-1/1") {
		t.Errorf("brief with a ref does not name it:\n%s", b)
	}
}
