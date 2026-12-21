package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const (
	chargeback = "A chargeback shows on every statement it covers"
	desc4073   = "Chargebacks.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n* " + chargeback + "\n"
	desc4080   = "Search route.\n\n## Acceptance criteria\n\n* Search finds statements\n"
)

// chargebackRig is a case where XY-4073's builder asks, as QA proposed, to move
// the chargeback criterion to XY-4080, and QA then fails the ticket on it.
// It returns the rig, the tracker with both tickets, and the scheduler.
func chargebackRig(t *testing.T) (*rig, *criteriaTracker, *Scheduler, chan int64) {
	t.Helper()
	r := newRig(t)
	r.tracker.add(tracker.Ticket{ID: "id-XY-4073", Key: "XY-4073", Title: "Chargebacks", Description: desc4073})
	ct := newCriteriaTracker(r.tracker, map[string]string{"XY-4073": desc4073, "XY-4080": desc4080})
	filed := make(chan int64, 1)
	r.gate.onRun = func(key string, run int) {
		if run != 1 {
			// Judged again once decided, the ticket passes.
			r.gate.mu.Lock()
			delete(r.gate.outcomes, key)
			r.gate.mu.Unlock()
			return
		}
		d, err := decision.FileRequest(context.Background(), r.store, r.runID, decision.Request{Ticket: key,
			Summary: "Move the chargeback criterion to the Search route", Criterion: chargeback, MoveTo: []string{"XY-4080"}, ProposedBy: "qa"})
		if err != nil {
			t.Error(err)
			return
		}
		r.gate.mu.Lock()
		r.gate.outcomes[key] = review.Outcome{Waiting: []review.Requested{{Decision: d.ID, Criterion: chargeback}},
			Aside: []review.Finding{{Severity: review.MustFix, File: "search.go", Summary: chargeback + ": not in search"}}}
		r.gate.mu.Unlock()
		filed <- d.ID
	}
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, r.store
	return r, ct, s, filed
}

// While the request is open, QA's must-fix on its criterion does not stall
// the ticket: it waits on the decision, with that reason. A person's
// "apply" moves the criterion in the tracker, comments on each ticket, and
// resumes the ticket, whose gate then judges its updated criteria.
func TestATicketRequestHoldsTheTicketUntilAPersonAppliesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ct, s, filed := chargebackRig(t)
	done := runAsync(ctx, s)
	id := <-filed
	d, err := r.store.PersonDecisionByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	waitForTicket(t, r, "XY-4073", StateHeld, decision.Waits(d))
	r.gate.mu.Lock()
	first := r.gate.inputs[0]
	r.gate.mu.Unlock()
	if got := first.Requested(ctx); len(got) != 1 || got[0].Decision != id || got[0].Criterion != chargeback {
		t.Errorf("the gate's open requests = %+v, want decision %d on the chargeback criterion", got, id)
	}
	if evs, _ := r.store.ListSubjectEvents(ctx, r.runID, "XY-4073", EventStalled); len(evs) != 0 {
		t.Fatalf("stall events = %+v, want none while the request is open", evs)
	}
	passes(t, r, 5)
	select {
	case err := <-done:
		t.Fatalf("run ended while its ticket waits on the request: %v", err)
	default:
	}

	if _, err := decision.Answer(ctx, r.store, id, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertMoved(t, r, ct)
	if got, _ := r.store.PersonDecisionByID(ctx, id); got.AppliedAt.IsZero() {
		t.Error("the request's decision is not marked applied")
	}
}

// assertMoved checks the chargeback criterion moved from XY-4073 to XY-4080
// with a comment on each, and XY-4073 resumed and passed on its new criteria.
func assertMoved(t *testing.T, r *rig, ct *criteriaTracker) {
	t.Helper()
	if got := tracker.CriteriaItems(ct.description("XY-4073")); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4073 criteria = %q, want the chargeback criterion moved off", got)
	}
	if got := tracker.CriteriaItems(ct.description("XY-4080")); !slices.Equal(got, []string{"Search finds statements", chargeback}) {
		t.Errorf("XY-4080 criteria = %q, want the chargeback criterion added", got)
	}
	for _, key := range []string{"XY-4073", "XY-4080"} {
		cs := r.tracker.commentsOn(key)
		if !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, chargeback) && strings.Contains(c, "decision") }) {
			t.Errorf("comments on %s = %q, want one naming the request", key, cs)
		}
	}
	assertOnePrompt(t, r.resumes(), "applied", "A chargeback is recorded")
	if n := len(r.gate.inputs); n != 2 || strings.Contains(r.gate.inputs[1].Criteria, chargeback) {
		t.Errorf("gate runs = %d, want a second judging the updated criteria (%q)", n, r.gate.inputs[n-1].Criteria)
	}
	if tk := r.ticket(t, "XY-4073"); tk.State != StateDone {
		t.Errorf("XY-4073 = %q, want done", tk.State)
	}
}

// A person who answers "apply" while QA is still judging the ticket, before
// afm applies it, keeps the criterion set aside: the gate still sees the
// request, gives no fix round for it, and the ticket waits for the apply.
func TestAnAnswerDuringTheGateKeepsTheCriterionSetAside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ct, s, _ := chargebackRig(t)
	r.gate.onRun = nil
	var seen [][]review.Requested
	r.gate.judge = func(in review.Input, run int) review.Outcome {
		if run == 1 {
			d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: in.Key,
				Summary: "Move the chargeback criterion", Criterion: chargeback, MoveTo: []string{"XY-4080"}, ProposedBy: "qa"})
			if err == nil {
				_, err = decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm)
			}
			if err != nil {
				t.Error(err)
			}
		}
		reqs := in.Requested(ctx)
		seen = append(seen, reqs)
		if len(reqs) > 0 {
			return review.Outcome{Waiting: reqs, Aside: []review.Finding{{Severity: review.MustFix, Summary: chargeback}}}
		}
		return review.Outcome{Passed: true}
	}
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(seen) != 2 || len(seen[0]) != 1 || seen[0][0].Criterion != chargeback || len(seen[1]) != 0 {
		t.Fatalf("requests the gate saw = %+v, want the answered one in round 1 and none once applied", seen)
	}
	assertMoved(t, r, ct)
}

// Rejecting the request resumes the ticket on its criteria as they were.
func TestARejectedTicketRequestResumesTheTicketOnItsCriteria(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ct, s, filed := chargebackRig(t)
	done := runAsync(ctx, s)
	id := <-filed
	if _, err := decision.Answer(ctx, r.store, id, "2", "build it here", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ct.description("XY-4073") != desc4073 || ct.description("XY-4080") != desc4080 {
		t.Errorf("descriptions changed on a rejected request")
	}
	assertOnePrompt(t, r.resumes(), "rejected", chargeback, "build it here")
}

// Asking in the tracker leaves the request on the tickets and holds the
// ticket for a person, so the run ends.
func TestATicketRequestAskedInTheTrackerHoldsTheTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, s, filed := chargebackRig(t)
	done := runAsync(ctx, s)
	id := <-filed
	if _, err := decision.Answer(ctx, r.store, id, "3", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "XY-4073"); tk.State != StateHeld {
		t.Errorf("XY-4073 = %q, want held for a person", tk.State)
	}
	if n := len(r.resumes()); n != 0 {
		t.Errorf("%d resumes, want none", n)
	}
	for _, key := range []string{"XY-4073", "XY-4080"} {
		if cs := r.tracker.commentsOn(key); !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, chargeback) }) {
			t.Errorf("comments on %s = %q, want the request left for its owner", key, cs)
		}
	}
}
