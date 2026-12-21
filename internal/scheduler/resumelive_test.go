package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldWithPR is a run that held DEV-1 for a person after its pull request
// 100 opened, its builder session sess-DEV-1 and worktree kept, while
// DEV-2's pull request 200 waits for a merge, so the run goes on.
func heldWithPR(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.sandboxes.kept = true
	r.tracker.state["DEV-1"], r.tracker.state["DEV-2"] = "In Progress", "In Progress"
	r.shipper.published["DEV-1"], r.shipper.published["DEV-2"] = 100, 200
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "CI kept failing", PR: 100, Attempt: 1, Decision: "needs a person"})
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "sess-DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateReview, Branch: "afm/dev-2", PR: 200, Attempts: 1}, "sess-DEV-2")
	reviewed(t, r, r.runID, "DEV-2", cleanReview)
	return r
}

// restarted runs the rig's run once and stops it, as a server restart
// does, then continues it in a new scheduler, set up by setup before it
// starts, returning that run.
func restarted(t *testing.T, r *rig, setup func(*Scheduler)) chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	first := r.scheduler(t, 1)
	planned(first, "DEV-1", "DEV-2")
	stopped := runAsync(ctx, first)
	passes(t, r, 5)
	cancel()
	if err := finish(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("first start = %v, want stopped by the restart", err)
	}
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	if setup != nil {
		setup(s)
	}
	done := runAsync(context.Background(), s)
	// Past its carry-on and polling, as a run is when a person acts on it.
	passes(t, r, 5)
	return done
}

// resumeLive resumes DEV-1 in the running run as POST /tickets/{key}/resume
// does: the request kept, the ticket marked resumed, and the tracker moved
// back to ready.
func resumeLive(t *testing.T, r *rig) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "ana",
		Note: "the flaky test is fixed on main", Reason: "CI kept failing", Session: "sess-DEV-1"}); err != nil {
		t.Fatal(err)
	}
	tk := r.ticket(t, "DEV-1")
	tk.State = StateResumed
	if err := r.store.SaveTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if err := r.tracker.MoveTo(ctx, "DEV-1", "Todo"); err != nil {
		t.Fatal(err)
	}
}

func TestResumeInAContinuedRunStartsTheHeldTicketAtTheNextPoll(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	done := restarted(t, r, nil)
	resumeLive(t, r)
	waitFor(t, "the held builder to be resumed", func() bool {
		r.builder.mu.Lock()
		defer r.builder.mu.Unlock()
		return len(r.builder.resumes) > 0
	})
	r.builder.mu.Lock()
	first := r.builder.resumes[0]
	r.builder.mu.Unlock()
	if first.SessionID != "sess-DEV-1" || !strings.Contains(first.Prompt, "the flaky test is fixed on main") {
		t.Errorf("resumed %q with %q, want sess-DEV-1 given the note", first.SessionID, first.Prompt)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if tk := r.ticket(t, "DEV-1"); tk.PR != 100 || tk.Branch != "afm/dev-1" {
		t.Errorf("DEV-1 = PR %d on %q, want its pull request 100 on afm/dev-1", tk.PR, tk.Branch)
	}
	if b := resumedEvent(t, r); b.By != "ana" || b.Session != "sess-DEV-1" {
		t.Errorf("resumed event = %+v, want ana's resume into sess-DEV-1", b)
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A ticket resumed before the server restarted is built on its branch,
// toward its pull request, once the continued run lists it.
func TestTicketResumedBeforeARestartBuildsOnItsBranch(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	resumeLive(t, r)
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	done := runAsync(context.Background(), s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if tk := r.ticket(t, "DEV-1"); tk.PR != 100 || tk.Branch != "afm/dev-1" {
		t.Errorf("DEV-1 = PR %d on %q, want its pull request 100 on afm/dev-1", tk.PR, tk.Branch)
	}
	if b := resumedEvent(t, r); b.Session != "sess-DEV-1" {
		t.Errorf("resumed event = %+v, want sess-DEV-1 resumed", b)
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestReworkInAContinuedRunUpdatesAHeldTicketsOpenPullRequest(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	pc := &prComments{}
	done := restarted(t, r, func(s *Scheduler) { s.d.Reviews, s.d.Reworks, s.cfg.ChangeRounds = pc, r.store, 2 })
	r.shipper.mu.Lock()
	before := r.shipper.publishes["DEV-1"]
	r.shipper.mu.Unlock()
	rw := r.askRework(t, "Rename the --run flag to --in.")
	waitFor(t, "the round to end", func() bool { return len(pc.said()) == 2 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if got := r.rework(t, rw.ID); !strings.Contains(got.Outcome, "round 1") {
		t.Errorf("rework = %+v, want it taken as round 1", got)
	}
	r.shipper.mu.Lock()
	pushed := r.shipper.publishes["DEV-1"] - before
	r.shipper.mu.Unlock()
	if pushed != 1 || r.ticket(t, "DEV-1").PR != 100 {
		t.Errorf("%d pushes, PR %d; want pull request 100 updated once", pushed, r.ticket(t, "DEV-1").PR)
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A save that names no branch or pull request, as a hold or a queue
// listing makes, keeps the ones the ticket has, so afm rework and afm
// resume still find its open pull request.
func TestHoldingATicketKeepsItsBranchAndPullRequest(t *testing.T) {
	t.Parallel()
	for _, state := range []string{StateHeld, StateQueued} {
		t.Run(state, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 100, Attempts: 2}, "")
			s := r.scheduler(t, 1)
			s.save(context.Background(), store.Ticket{Key: "DEV-1", State: state, Waits: "waits for something"})
			got := r.ticket(t, "DEV-1")
			if got.State != state || got.Waits != "waits for something" || got.Branch != "afm/dev-1" || got.PR != 100 || got.Attempts != 2 {
				t.Errorf("DEV-1 = %+v, want %s waiting, still on afm/dev-1 with PR 100 after 2 attempts", got, state)
			}
		})
	}
}

// A planned ticket the tracker's last read could not list says the read
// failed, not that the tracker did not list it ready.
func TestAFailedTrackerReadIsShownAsTheWait(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "Backlog"
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	ctx := context.Background()
	if err := s.launchReady(ctx, l); err != nil {
		t.Fatal(err)
	}
	if got := r.ticket(t, "DEV-1").Waits; got != WaitTracker {
		t.Fatalf("DEV-1 waits %q, want %q", got, WaitTracker)
	}
	r.tracker.failLists(errors.New("linear: 502"))
	if err := s.launchReady(ctx, l); err == nil {
		t.Fatal("launchReady = nil, want the read's error")
	}
	if got := r.ticket(t, "DEV-1").Waits; got == WaitTracker || !strings.Contains(got, "linear: 502") {
		t.Errorf("DEV-1 waits %q, want the failed read named", got)
	}
}
