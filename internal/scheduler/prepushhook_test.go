package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// probeFindings is what a repo's pre-push hook said, its colour codes
// already gone (github.HookRefused).
const probeFindings = "probe: 2 new/aggravated error(s)\n" +
	"src/table.tsx:40 Refactor this function to reduce its Cognitive Complexity from 22 to the 15 allowed.\n" +
	"pre-push: blocked"

func hookRefused() error {
	return fmt.Errorf("ship DEV-1: %w", &github.HookRefused{Branch: "afm/dev-1", Findings: probeFindings})
}

// hookRefusesUntilResumed has the repo's pre-push hook refuse DEV-1's push
// with err until its builder has been resumed refusals times, as a hook
// lets a fixed branch through.
func (r *rig) hookRefusesUntilResumed(err error, refusals int) {
	resumed := 0
	r.shipper.publishErr["DEV-1"] = err
	r.builder.onResume = func(string) {
		r.shipper.mu.Lock()
		defer r.shipper.mu.Unlock()
		if resumed++; resumed >= refusals {
			delete(r.shipper.publishErr, "DEV-1")
		}
	}
}

// After QA and review passed, the repo's
// pre-push hook refused the push for two findings, and afm stalled the
// ticket. The findings now go to the builder in a fix round, the ticket's
// checks run again through the review gate, and the branch is pushed
func TestAPushRefusedByTheHookGoesBackToTheBuilderAsAFixRound(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.hookRefusesUntilResumed(hookRefused(), 1)
	s := r.scheduler(t, 1)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Fatalf("DEV-1 = %q, want pushed after the fix round", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resume prompts = %q, want one fix round", prompts)
	}
	for _, want := range []string{"pre-push hook", "src/table.tsx:40 Refactor", "pre-push: blocked", "round 1 of"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("the fix round's prompt lacks %q:\n%s", want, prompts[0])
		}
	}
	if got := r.reviews(); got != 2 {
		t.Errorf("reviews = %d, want 2: the build's and one after the fix round", got)
	}
	if got := r.published(); got != 1 {
		t.Errorf("publishes = %d, want 1", got)
	}
}

// A hook that keeps refusing gets the ticket's fix rounds, then the ticket
// stalls with the hook's findings, unpushed.
func TestAHookThatKeepsRefusingStallsAfterTheFixRounds(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.hookRefusesUntilResumed(hookRefused(), 99)
	s := r.scheduler(t, 1)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q, want stalled", got)
	}
	if got := len(r.resumes()); got != s.ciRounds() {
		t.Errorf("resumes = %d, want %d fix rounds", got, s.ciRounds())
	}
	if got := r.published(); got != 0 {
		t.Errorf("publishes = %d, want none", got)
	}
	if c := strings.Join(r.tracker.commentsOn("DEV-1"), "\n"); !strings.Contains(c, "pre-push: blocked") {
		t.Errorf("comments = %q, want the stall to say what the hook found", c)
	}
}

// A refusal that is not about the change, as when the hook cannot reach
// its service, stalls with its reason and no fix round.
func TestAPushThatFailsForAnythingElseStillStalls(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.hookRefusesUntilResumed(errors.New("ship DEV-1: push afm/dev-1: probe: getaddrinfo ENOTFOUND sonar.example.com"), 1)
	s := r.scheduler(t, 1)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q, want stalled", got)
	}
	if got := len(r.resumes()); got != 0 {
		t.Errorf("resumes = %d, want no fix round", got)
	}
	if c := strings.Join(r.tracker.commentsOn("DEV-1"), "\n"); !strings.Contains(c, "ENOTFOUND") {
		t.Errorf("comments = %q, want the stall to give the reason", c)
	}
}
