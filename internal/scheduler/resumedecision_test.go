package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// holdDEV1 files a decision that holds DEV-1, the ticket heldWithPR held.
func holdDEV1(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "Keep the retry in DEV-1?", Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"},
		Options: []string{"Drop it", "Keep it"}, Recommended: 1, Reason: "it hides the failure"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A ticket held in progress in the tracker is
// resumed by the answer to the decision holding it as afm resume resumes
// it: moved to the ready status, marked resumed, and started by the same
// run in its builder session with the decision as its instruction.
func TestADecisionResumesAHeldTicketAsAfmResumeDoes(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "drop the retry"}})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	passes(t, r, 5)

	r.answerAndApply(t, d.ID)
	waitFor(t, "DEV-1's builder resumed", func() bool { return len(r.resumes()) > 0 })
	r.builder.mu.Lock()
	first := r.builder.resumes[0]
	r.builder.mu.Unlock()
	if first.SessionID != "sess-DEV-1" || !strings.Contains(first.Prompt, "Keep the retry in DEV-1") || !strings.Contains(first.Prompt, "drop the retry") {
		t.Errorf("resumed %q with %q, want sess-DEV-1 given the decision and the architect's reason", first.SessionID, first.Prompt)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Applying the decision moves the held ticket to the tracker's ready status
// and marks it resumed, the steps afm resume takes.
func TestApplyingADecisionMovesTheHeldTicketToReady(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	answer(t, r, d.ID)
	got, err := r.store.PersonDecisionByID(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := r.brokered(t, 1, &fakeArchitect{})
	s.d.Decisions = r.store
	a := &applying{d: got, tell: map[string][]string{}, changed: map[string][]string{}}
	s.resumeHeld(context.Background(), &loop{}, a, "DEV-1", "")

	if st := r.tracker.stateOf("DEV-1"); st != "Todo" {
		t.Errorf("DEV-1 is %q in the tracker, want Todo", st)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateResumed || tk.Waits != WaitResumeApplied || tk.PR != 100 {
		t.Errorf("DEV-1 = %+v, want resumed, waiting for the next read, still with PR 100", tk)
	}
}

// A decision's resume kept but the tracker never
// moved, so the ticket stayed held in progress. The next start of the run
// moves it to ready and builds it with the decision.
func TestStartRepairsADecisionResumeTheTrackerNeverSaw(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	if _, err := r.store.RequestResume(context.Background(), store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "Naresh",
		Note: "drop the retry", Reason: reasonHeldForDecision + "3: Keep the retry in DEV-1?", Session: "sess-DEV-1"}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)

	waitFor(t, "DEV-1's builder resumed", func() bool { return len(r.resumes()) > 0 })
	if p := r.resumes()[0]; !strings.Contains(p, "drop the retry") {
		t.Errorf("resumed with %q, want the decision's note", p)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A held ticket whose untaken resume a person asked for, not a decision,
// is left held: afm resume moved its tracker itself.
func TestStartLeavesAHeldTicketWithAPersonsResume(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	if _, err := r.store.RequestResume(context.Background(), store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "ana",
		Note: "try again", Reason: "CI kept failing"}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	l := newLoop()
	s.carryOn(context.Background(), l)
	if st := r.tracker.stateOf("DEV-1"); st != "In Progress" {
		t.Errorf("DEV-1 is %q in the tracker, want it left In Progress", st)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld {
		t.Errorf("DEV-1 = %q, want held", tk.State)
	}
}

// A decision answered after its ticket merged, closed or opened its pull
// request leaves it as it is, in the tracker and in the run, only keeping
// the resume, as before decisions moved the tracker.
func TestADecisionLeavesATicketThatIsNotHeld(t *testing.T) {
	t.Parallel()
	for _, state := range []string{StateDone, StateClosed, StateReview} {
		t.Run(state, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			r.tracker.state["DEV-1"] = "Done"
			savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: state, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "")
			s := r.scheduler(t, 1)
			s.d.Decisions = r.store
			ctx := context.Background()
			if err := s.resumeByDecision(ctx, "DEV-1", store.Resume{TicketKey: "DEV-1", By: "Naresh", Reason: reasonTicketRequest + "3"}); err != nil {
				t.Fatal(err)
			}
			if st := r.tracker.stateOf("DEV-1"); st != "Done" {
				t.Errorf("DEV-1 is %q in the tracker, want it left Done", st)
			}
			if tk := r.ticket(t, "DEV-1"); tk.State != state {
				t.Errorf("DEV-1 = %q, want %q", tk.State, state)
			}
			if rs, err := r.store.ListResumes(ctx, "DEV-1"); err != nil || len(rs) != 1 {
				t.Errorf("resumes = %+v, %v; want the one kept", rs, err)
			}
		})
	}
}

// An answered architect decision resumes the ticket it
// holds with the answer delivered to its builder session even when the
// architect cannot account for the answer, as afm resume --confirm with the
// answer as its note would. The hold is the conductor's to release.
func TestADecisionResumesItsTicketWhenTheArchitectCannotApplyIt(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	d := holdDEV1(t, r)
	s := r.brokered(t, 1, &fakeArchitect{err: errors.New("the architect's turn timed out")})
	s.d.Decisions = r.store
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	passes(t, r, 5)

	if _, err := decision.Answer(context.Background(), r.store, d.ID, "1", "keep it simple", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "DEV-1's builder resumed", func() bool { return len(r.resumes()) > 0 })
	r.builder.mu.Lock()
	first := r.builder.resumes[0]
	r.builder.mu.Unlock()
	if first.SessionID != "sess-DEV-1" || !strings.Contains(first.Prompt, "Drop it") || !strings.Contains(first.Prompt, "keep it simple") {
		t.Errorf("resumed %q with %q, want sess-DEV-1 given the chosen option and the note", first.SessionID, first.Prompt)
	}
	waitFor(t, "the decision marked applied", func() bool {
		got, err := r.store.PersonDecisionByID(context.Background(), d.ID)
		return err == nil && !got.AppliedAt.IsZero()
	})
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
