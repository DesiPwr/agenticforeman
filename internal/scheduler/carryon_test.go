package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// savedBefore records key in run as an earlier start of it left it, with
// its builder's session.
func savedBefore(t *testing.T, r *rig, runID int64, tk store.Ticket, session string) {
	t.Helper()
	ctx := context.Background()
	tk.RunID = runID
	if err := r.store.SaveTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if session == "" {
		return
	}
	if err := r.store.SaveSession(ctx, store.Session{ID: session, RunID: runID, TicketKey: tk.Key, Role: "builder", Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
}

// leftPR is the pull request an earlier start left open for DEV-1.
const leftPR = 1772

// openPR makes GitHub hold DEV-1's pull request leftPR open, as the run
// that opened it left it. A rig whose pull requests merge as they open has
// this one merge once afm publishes to it again.
func (r *rig) openPR() {
	r.shipper.mu.Lock()
	defer r.shipper.mu.Unlock()
	r.shipper.published["DEV-1"] = leftPR
	if r.shipper.autoMerge {
		r.shipper.onPublish = func(k string) {
			if k == "DEV-1" {
				r.shipper.merged[leftPR] = true
			}
		}
	}
}

func TestContinuedRunWaitsOnItsOpenPullRequestsWithoutRebuilding(t *testing.T) {
	t.Parallel()
	r, _, s := baseRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Review"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "dev-1-title-dev-1", PR: 1772, Attempts: 1}, "sess-1")
	reviewed(t, r, r.runID, "DEV-1", cleanReview)
	r.openPR()
	done := runAsync(context.Background(), s)
	waitFor(t, "the open pull request to be polled", func() bool { return r.ticket(t, "DEV-1").State == StateReview })
	select {
	case err := <-done:
		t.Fatalf("the run ended while DEV-1's pull request was open: %v", err)
	default:
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none: the pull request was open", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != 1772 {
		t.Errorf("DEV-1 = %s with PR %d, want done with 1772", tk.State, tk.PR)
	}
}

// A ticket a person's resume moved to a new run is that run's to build: a
// continue of the run it moved from leaves it alone, though the tracker
// lists it ready.
func TestContinuedRunLeavesATicketThatMovedToAnotherRun(t *testing.T) {
	t.Parallel()
	r, _, s := baseRig(t, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateResumed, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
	if err := r.store.MoveTicket(context.Background(), r.runID, "DEV-1", StateMoved, r.runID+1); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none: DEV-1 moved to run %d", n, r.runID+1)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateMoved || tk.MovedTo != r.runID+1 {
		t.Errorf("DEV-1 = %+v, want still moved to run %d", tk, r.runID+1)
	}
}

func TestContinuedRunResumesAnInterruptedBuilderInItsSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		state   string // as the run's stop left it
		tracker string
	}{
		{"stopped by the server", StateInterrupted, "Todo"},
		{"server crashed", StateBuilding, "In Progress"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			r.sandboxes.kept = true
			r.tracker.state["DEV-1"] = tc.tracker
			savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: tc.state, Branch: "dev-1-title-dev-1", Attempts: 1}, "sess-1")
			if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
				t.Fatalf("Run: %v", err)
			}
			wantSessionGoneOn(t, r, "sess-1")
			if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
				t.Errorf("DEV-1 = %s, want done", tk.State)
			}
		})
	}
}

// wantSessionGoneOn checks DEV-1's builder session went on, told afm
// stopped, rather than a new builder starting.
func wantSessionGoneOn(t *testing.T, r *rig, session string) {
	t.Helper()
	if len(r.builder.starts) != 0 {
		t.Errorf("%d new builders started, want the interrupted session resumed", len(r.builder.starts))
	}
	if len(r.builder.resumes) == 0 || r.builder.resumes[0].SessionID != session {
		t.Fatalf("resumes = %+v, want %s resumed", r.builder.resumes, session)
	}
	if p := r.builder.resumes[0].Prompt; !strings.Contains(p, "afm stopped") {
		t.Errorf("first prompt does not say afm stopped mid-build:\n%s", p)
	}
}

func TestContinuedRunTakesUpTheBranchAndPullRequestOfAnInterruptedTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	b := newBases("b1")
	s := r.scheduler(t, 1)
	s.d.Bases = b
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateInterrupted, Branch: "dev-1-title-dev-1-qa1", PR: 1772, Attempts: 2}, "sess-1")
	r.openPR()
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.sandboxes.madeOn(); !slices.Equal(got, []string{"DEV-1 dev-1-title-dev-1-qa1"}) {
		t.Errorf("worktrees made on %v, want DEV-1's own branch", got)
	}
	// A branch that already has the base is tried with a dry merge and not
	// merged into.
	if !slices.Contains(b.triedDry(), "DEV-1") || slices.Contains(b.caughtUp(), "DEV-1") {
		t.Errorf("dry merges %v, merges %v; want the base tried, not merged, before the builder resumed", b.triedDry(), b.caughtUp())
	}
	if tk := r.ticket(t, "DEV-1"); tk.PR != 1772 || tk.Attempts != 2 {
		t.Errorf("DEV-1 has PR %d after %d attempts, want 1772 after 2", tk.PR, tk.Attempts)
	}
}

func TestNewRunOfATicketWithAnOpenPullRequestReusesIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	b := newBases("b1")
	ctx := context.Background()
	earlier, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "stopped"})
	if err != nil {
		t.Fatal(err)
	}
	later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, earlier.ID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "afm/dev-1-old-title", PR: 1772, Attempts: 1}, "sess-old")
	reviewed(t, r, earlier.ID, "DEV-1", cleanReview)
	r.openPR()
	r.runID = later.ID
	s := r.scheduler(t, 1)
	s.d.Bases = b
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.sandboxes.madeOn(); !slices.Equal(got, []string{"DEV-1 afm/dev-1-old-title"}) {
		t.Errorf("worktrees made on %v, want the open pull request's branch", got)
	}
	if !slices.Contains(b.caughtUp(), "DEV-1") {
		t.Error("the base was not merged into the branch first")
	}
	if len(r.builder.resumes) == 0 || r.builder.resumes[0].SessionID != "sess-old" {
		t.Errorf("resumes = %+v, want the pull request's builder session resumed", r.builder.resumes)
	}
	if tk := r.ticket(t, "DEV-1"); tk.PR != 1772 || tk.Branch != "afm/dev-1-old-title" {
		t.Errorf("DEV-1 has PR %d on %s, want 1772 on its old branch", tk.PR, tk.Branch)
	}
	if n := len(r.shipper.published); n != 1 {
		t.Errorf("%d pull requests, want the one already open", n)
	}
}

func TestNewRunWatchesAPlannedTicketsOpenPullRequestFromAnEarlierRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	r.tracker.state["DEV-1"] = "In Review"
	ctx := context.Background()
	earlier, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "stopped"})
	if err != nil {
		t.Fatal(err)
	}
	later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, earlier.ID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "afm/dev-1-old-title", PR: 1772, Attempts: 1}, "sess-old")
	reviewed(t, r, earlier.ID, "DEV-1", cleanReview)
	r.openPR()
	r.runID = later.ID
	s := r.scheduler(t, 1)
	s.d.Plan = plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}}, nil)
	done := runAsync(ctx, s)
	waitFor(t, "the earlier pull request to be taken up", func() bool {
		tk, err := r.store.GetTicket(ctx, later.ID, "DEV-1")
		return err == nil && tk.State == StateReview && tk.PR == 1772
	})
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != 1772 {
		t.Errorf("DEV-1 = %s with PR %d, want done with 1772", tk.State, tk.PR)
	}
}
