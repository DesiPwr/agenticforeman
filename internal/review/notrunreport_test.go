package review

import (
	"slices"
	"strings"
	"testing"
)

// gateOK is a clean gate block after a report written outside it.
func gateOK(report string) string {
	return report + "\n\n" + reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "findings": []}`)
}

// held is what a gate reply holds the ticket on, with no pack settings.
func held(t *testing.T, reply string) gateVerdict {
	t.Helper()
	v, err := parseGate(reply)
	if err != nil {
		t.Fatalf("parseGate: %v", err)
	}
	return sortNotRun(v, nil, nil, nil, nil)
}

// A report's heading, a negated sentence, or words naming no check are not
// things the review did not run.
func TestGateReportThatNamesNothingNotRunDoesNotHold(t *testing.T) {
	tests := []struct{ name, report string }{
		{"bold label", "**Anything I could not run or read**"},
		{"markdown heading", "## Could not run"},
		{"heading naming more", "### Checks I could not run"},
		{"bold label with colon", "**Could not run:**"},
		{"bold label in a list", "- **Anything I could not run**: none"},
		{"nothing I could not run", "There were two nits and nothing I could not run."},
		{"there is nothing", "There is nothing I could not run."},
		{"colon none", "I could not run: none"},
		{"colon n/a", "could not run: n/a"},
		{"none before", "None of the checks could not run."},
		{"fragment", "Anything I could not run or read"},
		{"fragment with markdown", "Could not run or read**"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if v := held(t, gateOK(tt.report)); v.incomplete != "" {
				t.Errorf("incomplete = %q (items %q), want nothing held", v.incomplete, v.notRun)
			}
		})
	}
}

// A report that does say a check did not run still holds, and neither the
// item nor the suggested entry ends in markdown.
func TestGateReportNotRunItemsCarryNoMarkdown(t *testing.T) {
	tests := []struct{ name, report, want string }{
		{"plain", "I could not run the in-stack integration tests: Docker is down", "could not run the in-stack integration tests"},
		{"bold sentence", "I **could not run the database migration**", "could not run the database migration"},
		{"code span", "I could not run `make e2e`", "could not run make e2e"},
		{"under a heading", "## Could not run\n\nI could not run the database migration.", "could not run the database migration"},
		{"after a negation", "Nothing else failed, but I could not run the database migration.", "could not run the database migration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := parseGate(gateOK(tt.report))
			if err != nil {
				t.Fatalf("parseGate: %v", err)
			}
			v = sortNotRun(v, []string{"unrelated entry"}, nil, nil, nil)
			if !slices.Equal(v.notRun, []string{tt.want}) || v.incomplete != tt.want {
				t.Fatalf("items = %q, incomplete %q; want only %q", v.notRun, v.incomplete, tt.want)
			}
			for _, s := range v.suggested {
				if strings.ContainsAny(s.Entry[len(s.Entry)-1:], "*`~|") {
					t.Errorf("suggested entry %q ends in markdown", s.Entry)
				}
			}
		})
	}
}

// A negation with an exception, and a label followed by what did not run,
// still hold.
func TestGateReportExceptionsStillHold(t *testing.T) {
	tests := []struct{ name, report string }{
		{"exception", "There is nothing I could not run except the database migration."},
		{"bold sentence on its own line", "**I could not run the database migration.**"},
		{"after a bold label", "**Checks:** I could not run the database migration."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if v := held(t, gateOK(tt.report)); !strings.Contains(v.incomplete, "database migration") {
				t.Errorf("incomplete = %q, want the migration held", v.incomplete)
			}
		})
	}
}

// What the block's not_run or the marker says is never dropped as report
// words are.
func TestGateBlockNotRunStillHolds(t *testing.T) {
	reply := reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "not_run": "the database migration**", "findings": []}`)
	if v := held(t, reply); v.incomplete != "the database migration" {
		t.Errorf("incomplete = %q, want the block's item without markdown", v.incomplete)
	}
}
