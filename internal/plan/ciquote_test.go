package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestCIQuotes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		criterion string
		flagged   bool
	}{
		{"internal/app tests run in under 4 minutes, quoted from a CI run in the PR", true},
		{"Quote the CI run's timing in the pull request body", true},
		{"Paste the CI log showing the migration ran", true},
		{"Link the CI run in the PR description", true},
		{"internal/app tests run in under 4 minutes in CI", false},
		{"Quote the error message in the response body", false},
		{"CI runs the new package's tests", false},
	}
	for _, tt := range tests {
		got := CIQuotes("## Acceptance criteria\n\n* " + tt.criterion + "\n* the API returns totals")
		if tt.flagged != slices.Equal(got, []string{tt.criterion}) || (!tt.flagged && len(got) != 0) {
			t.Errorf("CIQuotes(%q) = %q, want flagged %v", tt.criterion, got, tt.flagged)
		}
	}
}

// A criterion that asks the builder to quote a CI run, which cannot exist before
// afm opens the pull request: the planner flags it, so it can be reworded
// before the plan is approved.
func TestPlannerFlagsACriterionAskingToQuoteACIRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}}
	tickets := samplePlanTickets()
	quote := "internal/app tests run in under 4 minutes, quoted from a CI run in the PR"
	tickets[1].Description = "## Acceptance criteria\n- " + quote + "\n- the API returns totals"
	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(ctx, tickets)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := p.Ticket("BILL-12")
	if !slices.Equal(e.CIQuotes, []string{quote}) {
		t.Errorf("BILL-12's CI quotes = %q, want %q", e.CIQuotes, quote)
	}
	out := Format(store.Run{ID: r.ID, Epic: "Billing"}, p, store.Plan{}, nil)
	for _, want := range []string{"Criteria to reword", "BILL-12: " + quote} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if other, ok := p.Ticket("BILL-13"); !ok || len(other.CIQuotes) != 0 {
		t.Errorf("BILL-13 flagged %q, want none", other.CIQuotes)
	}
}
