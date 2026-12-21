package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// retriedDraft is the draft fixture as a ticket can be in a run:
// its build stalled (the builder refused to fetch and merge), the run
// retried it by merging the base into the kept work and pushing, so its
// pull request is a draft on a new head sha8b, and the repo's branch rules
// require no review. The run then said CI passed on sha8b.
func retriedDraft(t *testing.T) *hookFixture {
	t.Helper()
	h, _ := draftHookFixture(t)
	h.prs.setDecision(8, "")
	h.event(t, scheduler.EventStalled, "DEV-28", `{"reason":"builder reported blocked: it may not git fetch or merge","pr":8,"attempt":1}`)
	h.event(t, scheduler.EventStallRetry, "DEV-28", `{"pr":8,"attempt":1,"decision":"afm merges the base again into the kept work"}`)
	h.push("sha8b")
	p := h.prs.pulls[8]
	p.MergeState = "draft"
	h.prs.pulls[8] = p
	h.event(t, scheduler.EventCIPending, "DEV-28", `{"pr":8,"head":"sha8b"}`)
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8b"}`)
	return h
}

// The run's verdict is afm's word that CI passed on the head: it counts
// only the checks the run does not ignore. GitHub's own read of the head
// may still show one running, as an ignored check or a stale answer does;
// the sweep marks the draft ready all the same.
func TestAStalledTicketRetriedByTheConductorWhoseCIThenPassesIsMarkedReady(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.setChecks("sha8b", github.Checks{Total: 4, Pending: 1})
	h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("CI passed after the retry: marked ready %v, want #8", readied)
	}
}

// GitHub's checks passing marks it ready too, whatever the run said last.
func TestARetriedDraftGreenOnGitHubIsMarkedReady(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.setChecks("sha8b", github.Checks{Total: 4})
	h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("marked ready %v, want #8", readied)
	}
}

// A green draft afm does not mark ready, here for a must-fix, always has
// a wait recorded saying why, even where no review is required, so it is
// never left with no next step.
func TestAGreenDraftAfmDoesNotMarkReadySaysWhy(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.setChecks("sha8b", github.Checks{Total: 4})
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	h.poll(t)
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("a must-fix open: marked ready %v, want none", readied)
	}
	wantCIItem(t, h.backendFixture, "1 must-fix finding")
}

// A draft GitHub refuses to mark ready goes to the inbox once it has been
// green for fifteen minutes, saying GitHub refused.
func TestADraftGitHubRefusesToMarkReadyGoesToTheInboxAfterFifteenMinutes(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.setChecks("sha8b", github.Checks{Total: 4})
	h.prs.set(func(f *fakePRs) { f.readyErr = errors.New("GraphQL: not allowed") })
	if err := h.b.watchPRs(context.Background()); err == nil {
		t.Fatal("refused: watchPRs = nil, want GitHub's refusal")
	}
	wantCIItem(t, h.backendFixture, "afm marks it ready for review")

	now := time.Now().Add(draftGreenLimit + time.Minute)
	h.b.cfg.Now = func() time.Time { return now }
	if err := h.b.watchPRs(context.Background()); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("refused again: watchPRs = %v, want GitHub's refusal", err)
	}
	items := dev28Items(t, h.backendFixture)
	if len(items) != 1 || items[0].Kind != "stuck" || !strings.Contains(items[0].Text, "GitHub refused to mark it ready") {
		t.Fatalf("items = %+v, want one stuck item saying GitHub refused", items)
	}
}

// After fifteen minutes green and a draft, the watchdog logs why afm has
// not marked it ready and puts it in the inbox, once per head.
func TestTheWatchdogPutsADraftGreenForFifteenMinutesInTheInbox(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.setChecks("sha8b", github.Checks{Total: 4})
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	var logged lockedLog
	h.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	now := time.Now().Add(14 * time.Minute)
	h.b.cfg.Now = func() time.Time { return now }
	h.poll(t)
	wantCIItem(t, h.backendFixture, "1 must-fix finding")

	now = time.Now().Add(draftGreenLimit + time.Minute)
	for range 2 {
		h.poll(t)
	}
	items := dev28Items(t, h.backendFixture)
	if len(items) != 1 || items[0].Kind != "stuck" || !strings.Contains(items[0].Text, "1 must-fix finding") ||
		!strings.Contains(items[0].Text, "still a draft") {
		t.Fatalf("items = %+v, want one stuck item saying why", items)
	}
	if n := strings.Count(logged.String(), "green draft afm has not marked ready"); n != 1 {
		t.Fatalf("logged the stuck draft %d times, want once:\n%s", n, logged.String())
	}
	evs, err := h.st.ListSubjectEvents(context.Background(), h.run.ID, "DEV-28", EventDraftStuck)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "1 must-fix finding") {
		t.Fatalf("stuck events = %+v, want one naming why", evs)
	}
	if need := epicNeeds(t, h.backendFixture); !slices.ContainsFunc(need.Items, func(n api.NeedItem) bool {
		return n.PR == 8 && n.Kind == api.NeedHeld && strings.Contains(n.Text, "1 must-fix finding")
	}) {
		t.Fatalf("needs me = %+v, want #8 held for a person, saying why", need)
	}

	// The must-fix cleared: the sweep marks it ready.
	h.event(t, review.EventReviewFindings, "DEV-28", `{"round":1,"findings":[]}`)
	h.poll(t)
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("must-fix cleared: marked ready %v, want #8", readied)
	}
}
