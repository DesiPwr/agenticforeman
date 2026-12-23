package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const (
	quotedCriterion = `A test sends one item of each size from "S" to "XL", and checks the record carries the right size code.`
	// The same, as it arrives escaped once more than the JSON needs.
	escapedCriterion = `A test sends one item of each size from \\"S\\" to \\"XL\\", and checks the record carries the right size code.`
	keptCriterion    = "A size is recorded"
)

// Splitting a criterion files the new ticket with the text the ticket has
// and takes it off the source, however the request escaped its quotes.
func TestARequestSplitsAQuotedCriterion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, onTicket, requested string
	}{
		{name: "straight quotes", onTicket: quotedCriterion, requested: quotedCriterion},
		{name: "escaped quotes", onTicket: quotedCriterion, requested: escapedCriterion},
		{name: "quoted as a string", onTicket: quotedCriterion, requested: `"A test sends one item of each size from \"S\" to \"XL\", and checks the record carries the right size code."`},
		{name: "no quotes", onTicket: "A test sends one item of each size", requested: "A test sends one item of each size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4079", Title: "Sizes", Status: "Todo",
				Description: "Sizes.\n\n## Acceptance criteria\n\n* " + keptCriterion + "\n* " + tc.onTicket + "\n"})
			rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4079", Summary: "Test every size",
				Criterion: tc.requested, Criteria: []string{tc.requested}, ProposedBy: "qa"})

			if d.AppliedAt.IsZero() {
				t.Fatalf("decision = state %q, error %q; want it applied", d.State, d.ApplyError)
			}
			filed := rg.applySteps(t, "XY-4079")[StepFiled].Filed
			if got := tracker.CriteriaItems(read(filed).Description); !slices.Equal(got, []string{tc.onTicket}) {
				t.Errorf("%s criteria = %q, want the ticket's own text once", filed, got)
			}
			if got := tracker.CriteriaItems(read("XY-4079").Description); !slices.Equal(got, []string{keptCriterion}) {
				t.Errorf("XY-4079 criteria = %q, want the split one removed", got)
			}
		})
	}
}

// A decision's own split action matches an escaped quote the same way.
func TestAnOptionSplitsAnEscapedCriterion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	desc := "Sizes.\n\n## Acceptance criteria\n\n* " + keptCriterion + "\n* " + quotedCriterion + "\n"
	r := newRig(t)
	at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4082": desc})}
	d := store.PersonDecision{ID: 7, Answer: 1, AnsweredBy: "Naresh", Question: "Split sizes?", Tickets: []string{"XY-4082"},
		Hold: []string{"XY-4082"}, Options: []string{"Split it", "Keep it"},
		Actions: []store.TrackerAction{{Option: 1, From: "XY-4082", Title: "Test every size", Criteria: []string{escapedCriterion}}}}
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = at, r.store

	if err := s.applyActions(ctx, newLoop(), &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}); err != nil {
		t.Fatal(err)
	}
	if filed := at.filed(); len(filed) != 1 || !slices.Equal(tracker.CriteriaItems(filed[0].Description), []string{quotedCriterion}) {
		t.Errorf("filed = %+v, want one ticket carrying the criterion as the source had it", filed)
	}
	if got := tracker.CriteriaItems(at.description("XY-4082")); !slices.Equal(got, []string{keptCriterion}) {
		t.Errorf("XY-4082 criteria = %q, want the split one moved off", got)
	}
}
