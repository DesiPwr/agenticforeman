package review

import (
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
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

// A match cut short at a colon or a dot is judged on the rest of its
// sentence, and words such as "checks" or "suite" name what did not run.
func TestGateReportNamedAfterTheCutStillHolds(t *testing.T) {
	tests := []struct{ name, report, want string }{
		{"command after a colon", "I could not run: make e2e", "could not run: make e2e"},
		{"path in a code span", "I could not run `./scripts/e2e.sh`", "could not run ./scripts/e2e.sh"},
		{"path, more after it", "I could not run ./scripts/e2e.sh. The rest passed.", "could not run ./scripts/e2e.sh"},
		{"full suite", "I could not run the full suite", "could not run the full suite"},
		{"checks", "I could not run the checks.", "could not run the checks"},
		{"whole gate", "I could not run the whole gate", "could not run the whole gate"},
		{"checks after a colon", "I could not run: the checks", "could not run: the checks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := held(t, gateOK(tt.report))
			if v.incomplete != tt.want {
				t.Errorf("incomplete = %q (dropped %+v), want %q", v.incomplete, v.dropped, tt.want)
			}
		})
	}
}

// The checks that passed do not answer for a report naming checks in general.
func TestGateReportGeneralChecksNotAnsweredByAPass(t *testing.T) {
	v, err := parseGate(gateOK("I could not run the checks"))
	if err != nil {
		t.Fatalf("parseGate: %v", err)
	}
	v = sortNotRun(v, nil, nil, nil, []gatenotes.Check{{Name: "lint", Command: "make lint"}})
	if v.incomplete != "could not run the checks" {
		t.Errorf("incomplete = %q (dropped %+v), want the checks held", v.incomplete, v.dropped)
	}
}

// Underscore emphasis at an item's end goes as other markdown does; a name
// written with underscores keeps them.
func TestPlainStripsClosingUnderscores(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"strong", "could not run the __database migration__", "could not run the database migration"},
		{"emphasis", "could not run the _database migration_", "could not run the database migration"},
		{"opened before the item", "could not run the database migration__", "could not run the database migration"},
		{"emphasised code", "could not run _`make e2e`_", "could not run make e2e"},
		{"name in code", "could not run `__init__`", "could not run __init__"},
		{"name in bold code", "could not run **`__init__`**", "could not run __init__"},
		{"dotted name", "could not run pkg.__init__", "could not run pkg.__init__"},
		{"name inside", "could not run test_db", "could not run test_db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := plain(tt.in); got != tt.want {
				t.Errorf("plain(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// Both a report's item and the block's not_run lose underscore emphasis.
func TestGateItemsDoNotEndInUnderscores(t *testing.T) {
	block := reviewBlock(`{"marker": "BRANCH-REVIEW: OK", "not_run": "the _database migration_", "findings": []}`)
	for reply, want := range map[string]string{
		gateOK("I could not run the __database migration__"): "could not run the database migration",
		gateOK("I could not run the _database migration_."):  "could not run the database migration",
		block: "the database migration",
	} {
		if v := held(t, reply); v.incomplete != want {
			t.Errorf("incomplete = %q, want %q", v.incomplete, want)
		}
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

// A wholly bold line or a heading that states a named thing did not run is a
// statement, not a title, with or without a final period.
func TestGateReportStatementInATitleStillHolds(t *testing.T) {
	tests := []struct{ name, report, want string }{
		{"colon and reason", "**I could not run the integration tests: Docker is down**", "could not run the integration tests"},
		{"no period", "**I could not run the database migration**", "could not run the database migration"},
		{"no subject", "- **Could not run the database migration**", "Could not run the database migration"},
		{"underscore bold", "__We could not run the database migration__", "could not run the database migration"},
		{"command after a colon", "**Could not run: make e2e**", "Could not run: make e2e"},
		{"heading", "## I could not run the database migration", "could not run the database migration"},
		{"where it names it", "**I could not run on the real database**", "could not run on the real database"},
		{"two verbs and a name", "**I could not run or verify the migration**", "could not run or verify the migration"},
		{"a name, then none in brackets", "I could not run the database migration (none)", "could not run the database migration (none)"},
		{"a named subject after some", "Some integration tests could not run.", "Some integration tests could not run"},
		{"a name and why", "**I could not run the database migration, and why**", "could not run the database migration, and why"},
		{"a name after a slash", "## Not verified / could not run the database migration", "could not run the database migration"},
		{"a named subject before a slash", "## The linter could not run / not verified", "The linter could not run / not verified"},
		{"bold, named before", "**The integration tests could not run**", "The integration tests could not run"},
		{"plain, named before", "The integration tests could not run.", "The integration tests could not run"},
		{"part bold, named before", "**The integration tests** could not run", "The integration tests could not run"},
		{"named before, later clause", "Lint passed, but the database migration could not run.", "the database migration could not run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if v := held(t, gateOK(tt.report)); v.incomplete != tt.want {
				t.Errorf("incomplete = %q (dropped %+v), want %q", v.incomplete, v.dropped, tt.want)
			}
		})
	}
}

// Titles whose words around "could not run" name no check stay titles.
func TestGateReportTitlesStayTitles(t *testing.T) {
	for _, report := range []string{
		"**Anything I could not run or verify**",
		"## Checks I could not run or verify",
		"## What could not run",
		"**Checks that could not run**",
		"**What I could not run here**",
		"### Anything the reviewer could not run",
		"**Checks I genuinely could not run**",
		"**Could not run: none**",
		"## Checks I could not run locally",
		"## What I could not run in this sandbox",
		"**Could not run or verify in this environment**:",
		"**What I could not run and why**",
		"## Could not run / not verified",
		"## Checks I could not run (and why)",
		"**Anything I could not run, read or verify**",
		"## What I could not run, and the reasons",
		"## Not verified / could not run",
		"## Not verified (could not run)",
		"## Checks the reviewer could not run",
		"**Checks the reviewer could not run**",
		"Some checks could not run.",
		"## Why some checks could not run",
		"Here is everything the reviewer could not run:",
		"**Tests this review could not run**",
		"## Could not run (none)",
		"**Could not run** (none)",
		"## Could not run or read (n/a)",
		"Checks I could not run (none).",
		"Could not run: (nothing)",
	} {
		t.Run(report, func(t *testing.T) {
			if v := held(t, gateOK(report)); v.incomplete != "" {
				t.Errorf("incomplete = %q (items %q), want nothing held", v.incomplete, v.notRun)
			}
		})
	}
}
