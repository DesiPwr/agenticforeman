package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// planned gives s an approved plan of keys, so it lists every one.
func planned(s *Scheduler, keys ...string) {
	ts := make([]plan.Ticket, 0, len(keys))
	for _, k := range keys {
		ts = append(ts, plan.Ticket{Key: k})
	}
	s.d.Plan = plan.Derive(nil, ts, nil)
}

func TestContinuedRunKeepsHeldAndStalledTicketsWithTheirWork(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.tracker.state["DEV-1"], r.tracker.state["DEV-2"] = "In Progress", "In Progress"
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "checks failed", PR: leftPR, Attempt: 2, Decision: "needs a person"})
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: leftPR, Attempts: 2}, "sess-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateStalled, Branch: "afm/dev-2", Attempts: 1}, "sess-2")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none: both wait for a person", n)
	}
	for _, want := range []store.Ticket{
		{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: leftPR, Attempts: 2},
		{Key: "DEV-2", State: StateStalled, Branch: "afm/dev-2", Attempts: 1},
	} {
		got := r.ticket(t, want.Key)
		if got.State != want.State || got.Branch != want.Branch || got.PR != want.PR || got.Attempts != want.Attempts || got.Waits != "" {
			t.Errorf("%s = %s on %q with PR %d after %d attempts, waits %q; want %s on %q with PR %d after %d, no wait",
				want.Key, got.State, got.Branch, got.PR, got.Attempts, got.Waits, want.State, want.Branch, want.PR, want.Attempts)
		}
	}
}

func TestContinuedRunReworksAHeldTicketWithAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	r, pc, s := reworkRig(t, 2)
	r.tracker.state["DEV-1"] = "In Progress"
	r.shipper.published["DEV-1"] = 100
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "2 rounds of changes", PR: 100, Attempt: 1, Decision: "needs a person"})
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "sess-DEV-1")
	planned(s, "DEV-1")
	rw := r.askRework(t, "Rename the --run flag to --in.")
	done := runAsync(context.Background(), s)
	waitFor(t, "the round to end", func() bool { return len(pc.said()) == 2 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if got := r.rework(t, rw.ID); !strings.Contains(got.Outcome, "round 1") {
		t.Errorf("rework = %+v, want it taken as round 1", got)
	}
	r.builder.mu.Lock()
	resumed := len(r.builder.resumes) == 1 && r.builder.resumes[0].SessionID == "sess-DEV-1"
	r.builder.mu.Unlock()
	if !resumed {
		t.Errorf("resumes = %q, want the held builder's session given the note", r.resumes())
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// heldLive is a live run's loop that held DEV-1 for a person after its pull
// request 100 opened, with no restart, and a person's rework of it.
func heldLive(t *testing.T) (*rig, *Scheduler, *loop, store.Rework) {
	t.Helper()
	r, _, s := reworkRig(t, 2)
	r.shipper.published["DEV-1"] = 100
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "CI kept failing", PR: 100, Attempt: 1, Decision: "needs a person"})
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 100, Attempts: 1}, "sess-DEV-1")
	rw := r.askRework(t, "Fix the flaky test.")
	l := newLoop()
	l.seen["DEV-1"] = true
	return r, s, l, rw
}

// The API accepts a rework of a held ticket with an open pull request, so
// a live run sends it back rather than refusing it.
func TestLiveRunReworksATicketItHeldWithAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	r, s, l, rw := heldLive(t)
	s.checkReworks(context.Background(), l)
	if got := r.rework(t, rw.ID); !strings.Contains(got.Outcome, "round 1") || !l.inflight["DEV-1"] {
		t.Fatalf("rework = %+v, inflight %v; want it taken as round 1", got, l.inflight)
	}
	select {
	case res := <-l.results:
		if res.pr == nil || res.pr.Number != 100 || res.session != "sess-DEV-1" {
			t.Errorf("round ended with %+v, want pull request 100 pushed again from the held builder's session", res)
		}
	case <-time.After(waitLimit):
		t.Fatal("the round never ended")
	}
}

func TestLiveRunReworkWaitsWhileTheArchitectDecidesTheStall(t *testing.T) {
	t.Parallel()
	r, s, l, rw := heldLive(t)
	l.stalls["DEV-1"] = &stalled{}
	s.checkReworks(context.Background(), l)
	if got := r.rework(t, rw.ID); !got.TakenAt.IsZero() || l.inflight["DEV-1"] {
		t.Errorf("rework = %+v, inflight %v; want it left for after the decision", got, l.inflight)
	}
}

// stallEvent records a stall event of kind on key in the rig's run.
func (r *rig) stallEvent(t *testing.T, key, kind string, b stallBody) {
	t.Helper()
	body, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: kind, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

func TestContinuedRunRepairsAHeldTicketAnEarlierContinueReQueued(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.tracker.state["DEV-1"], r.tracker.state["DEV-2"] = "In Progress", "In Progress"
	for _, key := range []string{"DEV-1", "DEV-2"} {
		r.stallEvent(t, key, EventStalled, stallBody{Reason: "checks failed", Ref: "refs/afm/" + key, PR: leftPR, Attempt: 1})
		r.stallEvent(t, key, EventStallAsked, stallBody{Attempt: 1})
	}
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "checks failed", PR: leftPR, Attempt: 1, Decision: "needs a person"})
	// As an earlier afm's continue left them: queued, the branch and PR gone.
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateQueued, Waits: WaitTracker}, "sess-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateQueued, Waits: WaitTracker}, "sess-2")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts) + len(r.builder.resumes); n != 0 {
		t.Errorf("%d builder turns, want none: both wait for a person", n)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if got := r.ticket(t, key); got.State != StateHeld || got.PR != leftPR || got.Waits != "" {
			t.Errorf("%s = %s with PR %d, waits %q; want held again with PR %d", key, got.State, got.PR, got.Waits, leftPR)
		}
	}
}

func TestRepairLeavesATicketAPersonResumedAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.state["DEV-1"] = "In Progress"
	r.stallEvent(t, "DEV-1", EventStallHeld, stallBody{Reason: "checks failed", PR: leftPR, Decision: "needs a person"})
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventResumed, Subject: "DEV-1", Body: `{"by":"ana"}`}); err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateQueued, Waits: WaitTracker}, "")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1"); got.PR != 0 || !strings.Contains(got.Waits, "In Progress") {
		t.Errorf("DEV-1 = %s with PR %d, waits %q; want it shown stuck, not restored", got.State, got.PR, got.Waits)
	}
}

func TestQueuedTicketAfmMovedInProgressIsShownStuck(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.tracker.state["DEV-1"], r.tracker.state["DEV-2"] = "In Progress", "Backlog"
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stuck := r.ticket(t, "DEV-1")
	if stuck.State != StateHeld || !strings.Contains(stuck.Waits, "stuck") || !strings.Contains(stuck.Waits, "In Progress") {
		t.Errorf("DEV-1 = %s, waits %q; want held as stuck In Progress", stuck.State, stuck.Waits)
	}
	if got := r.ticket(t, "DEV-2"); got.Waits != WaitTracker {
		t.Errorf("DEV-2 waits %q, want %q: a person has not readied it yet", got.Waits, WaitTracker)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventTicketState)
	if err != nil || len(evs) != 1 || evs[0].Body != StateHeld {
		t.Errorf("DEV-1's state events = %v, %v; want one saying held", evs, err)
	}
}
