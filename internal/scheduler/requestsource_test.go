package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A filed ticket names where it came from in one plain line, never afm's
// decision wording.
func TestAFiledTicketNamesItsSourceInOnePlainLine(t *testing.T) {
	tests := []struct {
		name string
		r    decision.Request
		line string
	}{
		{"builder follow-up", decision.Request{Ticket: "XY-4573", Summary: "Export statements",
			Description: "Statements need an export.", Criteria: []string{"A statement exports as CSV"}, ProposedBy: "builder"},
			"Follow-up of XY-4573, raised by the builder."},
		{"no proposer is the builder", decision.Request{Ticket: "XY-4573", Summary: "Export statements",
			Criteria: []string{"A statement exports as CSV"}},
			"Follow-up of XY-4573, raised by the builder."},
		{"QA follow-up", decision.Request{Ticket: "XY-4573", Summary: "Export statements",
			Description: "Statements need an export.", Criteria: []string{"A statement exports as CSV"}, ProposedBy: "qa"},
			"Follow-up of XY-4573, raised by QA."},
		{"architect follow-up", decision.Request{Ticket: "XY-4573", Summary: "Export statements",
			Criteria: []string{"A statement exports as CSV"}, ProposedBy: "architect"},
			"Follow-up of XY-4573, raised by the architect."},
		{"review follow-up", decision.Request{Ticket: "XY-4573", Summary: "Export statements",
			Criteria: []string{"A statement exports as CSV"}, ProposedBy: "review"},
			"Follow-up of XY-4573, raised by the review."},
		{"split criterion", decision.Request{Ticket: "XY-4573", Summary: "Search finds refunds",
			Criterion: "Search finds refunds", ProposedBy: "qa"},
			"Split from XY-4573, raised by QA."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkSourceLine(t, tt.r, tt.line) })
	}
}

// checkSourceLine asserts r's filed description ends, before its criteria,
// with line, carries none of afm's decision wording nor the summary, and
// still holds its criteria as the join reads them.
func checkSourceLine(t *testing.T, r decision.Request, line string) {
	t.Helper()
	desc := requestedDescription(r)
	if strings.Count(desc, line) != 1 {
		t.Fatalf("description lacks the line %q once:\n%s", line, desc)
	}
	body := tracker.WithoutCriteria(desc)
	if !strings.HasSuffix(strings.TrimSpace(body), line) {
		t.Errorf("the source line does not end the description before its criteria:\n%s", desc)
	}
	for _, internal := range []string{"decision", "chose", "ticket request", "Filed by afm", "Apply it", r.Summary} {
		if strings.Contains(body, internal) {
			t.Errorf("description carries afm's wording %q:\n%s", internal, desc)
		}
	}
	if got, want := tracker.CriteriaItems(desc), r.AllCriteria(); !slices.Equal(got, want) {
		t.Errorf("join finds criteria %q, want %q", got, want)
	}
}
