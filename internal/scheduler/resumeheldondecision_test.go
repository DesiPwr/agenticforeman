package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket
// held on a decision and resumed as afm resume resumes it waits for that
// decision while it is open, which is why afm resume now answers it, and
// starts in its builder session with the resume's note at the run's next
// poll once the resume answers the decision as applied.
func TestATicketHeldOnADecisionAndResumedStartsOnceTheResumeAnswersIt(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	ctx := context.Background()
	held := r.ticket(t, "DEV-1")
	if _, err := ResumeTicket(ctx, r.tracker, r.store, "Todo", true, held, store.Resume{RunID: r.runID, TicketKey: "DEV-1",
		By: "ana", Note: "the pack is fixed", Reason: "CI kept failing", Session: "sess-DEV-1"}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(ctx, s)
	passes(t, r, 5)
	if n := len(r.resumes()); n != 0 {
		t.Fatalf("DEV-1's builder resumed %d times while decision %d is open, want none", n, d.ID)
	}
	if tk := r.ticket(t, "DEV-1"); !strings.HasPrefix(tk.Waits, decision.WaitingForYou) {
		t.Errorf("DEV-1 waits %q, want it to name the open decision", tk.Waits)
	}

	if _, err := decision.AnswerAsApplied(ctx, r.store, d.ID, "ana resumed DEV-1: the pack is fixed", "ana"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "DEV-1's builder resumed", func() bool { return len(r.resumes()) > 0 })
	if p := r.resumes()[0]; !strings.Contains(p, "the pack is fixed") {
		t.Errorf("resumed with %q, want the resume's note", p)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
