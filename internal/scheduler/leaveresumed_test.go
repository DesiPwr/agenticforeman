package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket another running run listed resumed (as when one run took
// another's decision) leaves that run once this run's resumed build
// of it reaches review, so its newest row is the one in review here and
// the merge line counts it as moving, not as resumed.
func TestAResumedBuildThatReachesReviewLeavesTheRunsThatHadItOnlyResumed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := heldWithPR(t)
	other, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.2", StartedBy: "test", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, other.ID, store.Ticket{Key: "DEV-1", State: StateResumed, Waits: WaitResumeApplied}, "")
	resumeLive(t, r)
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	var evs []store.Event
	waitFor(t, "DEV-1 to leave the run that had it resumed", func() bool {
		evs, err = r.store.ListSubjectEvents(ctx, other.ID, "DEV-1", EventLeftResumed)
		return err == nil && len(evs) > 0
	})
	if _, err := r.store.GetTicket(ctx, other.ID, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("run %d still has DEV-1: err = %v, want it gone once it reached review here", other.ID, err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "pull request #100") {
		t.Errorf("run %d's events = %+v, want one saying DEV-1 reached review with pull request #100 elsewhere", other.ID, evs)
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
