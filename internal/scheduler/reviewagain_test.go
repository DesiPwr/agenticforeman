package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// reviewed records afm's review of key in run as the gate does before a
// push: body is the round's review.Recorded.
func reviewed(t *testing.T, r *rig, runID int64, key, body string) {
	t.Helper()
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: runID, Kind: review.EventReviewFindings, Subject: key, Body: body}); err != nil {
		t.Fatal(err)
	}
}

// cleanReview is a review round that found nothing.
const cleanReview = `{"round":0,"findings":[]}`

// A run that takes up a pull request after a restart goes on waiting on it
// only when afm's latest review of it is clean; else nothing would ever
// mark its draft ready, so it builds it again on its branch and the gate
// reviews it.
func TestAContinuedRunReviewsAPullRequestWithoutACleanReviewInsteadOfWaiting(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		review string // the latest review_findings body, "" for none
		why    string
	}{
		{"no review", "", "afm has no review of it"},
		{"a must-fix", `{"round":1,"findings":[{"severity":"must-fix","file":"a.go","line":3,"summary":"no test"}]}`,
			"left 1 must-fix finding"},
		{"incomplete", `{"round":0,"findings":[],"incomplete":"the browser suite could not start"}`,
			"could not run in full: the browser suite could not start"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, "DEV-1")
			r.sandboxes.kept = true
			r.tracker.state["DEV-1"] = "In Review"
			savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "dev-1-title-dev-1", PR: leftPR, Attempts: 1}, "sess-1")
			if tc.review != "" {
				reviewed(t, r, r.runID, "DEV-1", cleanReview)
				reviewed(t, r, r.runID, "DEV-1", tc.review)
			}
			r.openPR()
			if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			wantReviewedAgain(t, r, tc.why)
		})
	}
}

// wantReviewedAgain checks DEV-1's builder went on in its session toward
// its open pull request, which then merged, and the run said why once.
func wantReviewedAgain(t *testing.T, r *rig, why string) {
	t.Helper()
	wantSessionGoneOn(t, r, "sess-1")
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != leftPR {
		t.Errorf("DEV-1 = %s with PR %d, want done with %d", tk.State, tk.PR, leftPR)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventReviewAgain)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, why) {
		t.Fatalf("review again events = %+v, want one saying %q", evs, why)
	}
}

// A pull request an earlier run left open with no clean review is reviewed
// too, read from the run that reviewed it.
func TestANewRunReviewsAnEarlierRunsPullRequestWithoutACleanReview(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Review"
	ctx := context.Background()
	earlier, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: store.RunStopped})
	if err != nil {
		t.Fatal(err)
	}
	later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, earlier.ID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "afm/dev-1-old-title", PR: leftPR, Attempts: 1}, "sess-old")
	reviewed(t, r, earlier.ID, "DEV-1", `{"round":0,"findings":[{"severity":"must-fix","summary":"no test"}]}`)
	r.openPR()
	r.runID = later.ID
	s := r.scheduler(t, 1)
	s.d.Plan = plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}}, nil)
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n == 0 {
		t.Fatal("no builder turn: the pull request with a must-fix was waited on, not reviewed")
	}
	if evs, err := r.store.ListSubjectEvents(ctx, later.ID, "DEV-1", EventReviewAgain); err != nil || len(evs) != 1 {
		t.Fatalf("review again events = %+v (%v), want one", evs, err)
	}
}
