package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Afm's review of #8 was clean and a person approved it, then the server
// restarted, stopping the run, and continued it waiting on #8. CI then
// passed on its head: the continued run's readier marks the draft ready
// at once, with no sweep, as it would have without the restart. The
// scheduler's side, asking the readier once CI passes after a restart,
// is TestAPullRequestARunResumesAfterARestartIsMarkedReadyOnceCIPasses.
func TestADraftARunResumesAfterARestartIsMarkedReadyOnceCIPasses(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	ctx := context.Background()
	h.prs.setDecision(8, "APPROVED")
	h.prs.approval = github.Approval{Approvers: []string{"ann"}}
	h.event(t, review.EventQAFindings, "DEV-28", `{"round":0,"findings":[]}`)
	h.event(t, review.EventReviewFindings, "DEV-28", `{"round":0,"findings":[]}`)
	h.setChecks("sha8", github.Checks{Total: 4, Pending: 2})
	h.event(t, scheduler.EventCIPending, "DEV-28", `{"pr":8,"head":"sha8"}`)
	h.poll(t)

	// The restart: the run stops, then the new server continues it, and
	// the continued run waits on #8 and sees CI pass.
	for _, state := range []string{store.RunStopped, store.RunRunning} {
		if err := h.st.SetRunState(ctx, h.run.ID, state); err != nil {
			t.Fatal(err)
		}
	}
	h.event(t, scheduler.EventCIPending, "DEV-28", `{"pr":8,"head":"sha8"}`)
	h.setChecks("sha8", github.Checks{Total: 4})
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8"}`)
	if err := h.b.readier(h.run.ID).MarkReady(ctx, "DEV-28"); err != nil {
		t.Fatal(err)
	}
	if readied, _ := h.prs.marks(); !slices.Equal(readied, []int{8}) {
		t.Fatalf("CI passed after the restart: marked ready %v, want #8", readied)
	}
}

// The readier keeps the sweep's rules: a must-fix leaves the draft a draft.
func TestTheReadierLeavesADraftWithAMustFix(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 4})
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8"}`)
	if err := h.b.readier(h.run.ID).MarkReady(context.Background(), "DEV-28"); err != nil {
		t.Fatal(err)
	}
	if readied, _ := h.prs.marks(); len(readied) != 0 {
		t.Fatalf("a must-fix open: marked ready %v, want none", readied)
	}
}

// A ticket the run does not have is an error, not a silent no-op.
func TestTheReadierRefusesATicketTheRunDoesNotHave(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	if err := h.b.readier(h.run.ID).MarkReady(context.Background(), "DEV-404"); err == nil {
		t.Fatal("MarkReady(DEV-404) = nil, want the store's miss")
	}
}

// While a green draft stays a draft, the run's ticket says why; once it is
// marked ready it says nothing.
func TestARunsTicketSaysWhyAGreenDraftIsStillADraft(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	ctx := context.Background()
	h.setChecks("sha8b", github.Checks{Total: 4})
	h.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	h.poll(t)
	tk, err := h.b.Ticket(ctx, api.RunRef(h.run.ID), "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tk.DraftWait, "1 must-fix finding") {
		t.Fatalf("draft wait = %q, want it to say the must-fix holds the green draft", tk.DraftWait)
	}

	h.event(t, review.EventReviewFindings, "DEV-28", `{"round":1,"findings":[]}`)
	h.poll(t)
	if tk, err = h.b.Ticket(ctx, api.RunRef(h.run.ID), "DEV-28"); err != nil {
		t.Fatal(err)
	}
	if tk.DraftWait != "" {
		t.Fatalf("marked ready: draft wait = %q, want none", tk.DraftWait)
	}
}

// A draft whose CI has not passed is not a green draft: CI says why.
func TestARunsTicketSaysNothingOfADraftNotGreenYet(t *testing.T) {
	t.Parallel()
	h, _ := draftHookFixture(t)
	h.setChecks("sha8", github.Checks{Total: 4, Pending: 1})
	h.poll(t)
	tk, err := h.b.Ticket(context.Background(), api.RunRef(h.run.ID), "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	if tk.DraftWait != "" {
		t.Fatalf("CI running: draft wait = %q, want none", tk.DraftWait)
	}
}
