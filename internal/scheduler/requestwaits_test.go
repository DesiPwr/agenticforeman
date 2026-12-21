package scheduler

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Once a ticket request's apply finishes,
// the ticket that waited on it no longer shows as waiting for that
// decision: it names the request it still waits on, and then none.
func TestATicketNoLongerWaitsForARequestOnceItIsApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	// A third criterion stays, so both moves leave the ticket some.
	src := desc4073 + "* A refund is recorded\n"
	ct := newCriteriaTracker(r.tracker, map[string]string{"XY-4073": src, "XY-4080": desc4080})
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, r.store
	file := func(criterion string) store.PersonDecision {
		d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "XY-4073", Summary: "Move it to search",
			Criterion: criterion, MoveTo: []string{"XY-4080"}, ProposedBy: "qa"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first, second := file(chargeback), file("A chargeback is recorded")
	l := newLoop()
	// Another build fills the one builder, so the ticket is not resumed
	// here once both are applied.
	l.inflight["XY-9"] = true
	l.requestWaits["XY-4073"] = &requestWait{t: tracker.Ticket{Key: "XY-4073", Description: src}, sb: sandbox.Sandbox{Branch: "afm/xy-4073"},
		attempt: 1, waits: []int64{first.ID, second.ID}}
	s.save(ctx, store.Ticket{Key: "XY-4073", State: StateHeld, Waits: decision.Waits(first)})

	apply := func(d store.PersonDecision) {
		t.Helper()
		if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
			t.Fatal(err)
		}
		s.applyRequests(ctx, l)
		if got, _ := r.store.PersonDecisionByID(ctx, d.ID); got.AppliedAt.IsZero() {
			t.Fatalf("decision %d is not applied: %+v", d.ID, got)
		}
	}
	apply(first)
	if got := r.ticket(t, "XY-4073").Waits; got != decision.Waits(second) {
		t.Errorf("after decision %d is applied XY-4073 waits %q, want %q", first.ID, got, decision.Waits(second))
	}
	apply(second)
	got := r.ticket(t, "XY-4073").Waits
	for _, d := range []store.PersonDecision{first, second} {
		if strings.Contains(got, "decision "+strconv.FormatInt(d.ID, 10)) {
			t.Errorf("after both are applied XY-4073 waits %q, want no decision named", got)
		}
	}
	if got == "" {
		t.Error("XY-4073 waits for nothing, want why it has not resumed yet")
	}
}
