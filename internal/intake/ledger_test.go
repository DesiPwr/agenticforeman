package intake

import (
	"errors"
	"strings"
	"testing"
)

var ledgerClauses = []IndexedClause{
	{ID: "prd@v1#1.s1", Requirement: "1", Sentence: 1, Text: "Totals show net, tax and gross."},
	{ID: "prd@v1#1.s2", Requirement: "1", Sentence: 2, Text: "Installers are Admins or Users like everyone else."},
	{ID: "prd@v1#2.s1", Requirement: "2", Sentence: 1, Text: "The legacy export is out of scope."},
}

func carryingDraft() DraftTicket {
	return DraftTicket{ID: "T1", Title: "Show totals", Kind: KindConsumer, Repo: "web", Size: "M",
		Criteria: []string{"Totals show net, tax and gross"}, Clauses: []string{"prd@v1#1.s1", "prd@v1#1.s2"}}
}

func TestCoverageUncarriedClauseBlocks(t *testing.T) {
	rows := Coverage(ledgerClauses, []DraftTicket{carryingDraft()}, nil)
	if got := Uncarried(rows); len(got) != 1 || got[0] != "prd@v1#2.s1" {
		t.Fatalf("uncarried = %v, want [prd@v1#2.s1]", got)
	}
	err := CheckCoverage(rows)
	if !errors.Is(err, ErrUncarried) || !strings.Contains(err.Error(), "prd@v1#2.s1") {
		t.Fatalf("check = %v, want ErrUncarried listing prd@v1#2.s1", err)
	}
	if r := rows[0]; r.Status != Carried || len(r.Drafts) != 1 || r.Drafts[0] != "T1" {
		t.Errorf("row 0 = %+v, want carried by T1", r)
	}
}

func TestCoverageDeferredWithAReasonClears(t *testing.T) {
	marks := []LedgerEntry{{Clause: "prd@v1#2.s1", Status: Deferred, Reason: "export moves to phase 2"}}
	rows := Coverage(ledgerClauses, []DraftTicket{carryingDraft()}, marks)
	if err := CheckCoverage(rows); err != nil {
		t.Fatalf("check = %v, want nil", err)
	}
	if r := rows[2]; r.Status != Deferred || r.Reason != "export moves to phase 2" {
		t.Errorf("row = %+v, want deferred with its reason", r)
	}
}

// A mark with no reason does not count: a deferral nobody can revisit is
// no deferral, so the clause stays uncarried.
func TestCoverageIgnoresAMarkWithoutAReason(t *testing.T) {
	marks := []LedgerEntry{{Clause: "prd@v1#2.s1", Status: Deferred, Reason: "  "}}
	rows := Coverage(ledgerClauses, []DraftTicket{carryingDraft()}, marks)
	if got := Uncarried(rows); len(got) != 1 {
		t.Fatalf("uncarried = %v, want the clause deferred without a reason", got)
	}
}

func TestCoverageCountsTrackerTickets(t *testing.T) {
	marks := []LedgerEntry{{Clause: "prd@v1#2.s1", Status: Carried, Tickets: []string{"DEV-9"}}}
	rows := Coverage(ledgerClauses, []DraftTicket{carryingDraft()}, marks)
	if r := rows[2]; r.Status != Carried || len(r.Tickets) != 1 || r.Tickets[0] != "DEV-9" {
		t.Errorf("row = %+v, want carried by DEV-9", r)
	}
	if err := CheckCoverage(rows); err != nil {
		t.Errorf("check = %v", err)
	}
}

func TestCoverageCarriedWinsOverAMark(t *testing.T) {
	marks := []LedgerEntry{{Clause: "prd@v1#1.s1", Status: NothingToBuild, Reason: "built"}}
	rows := Coverage(ledgerClauses, []DraftTicket{carryingDraft()}, marks)
	if r := rows[0]; r.Status != Carried || r.Reason != "" {
		t.Errorf("row = %+v, want carried with no reason", r)
	}
}

func TestCoverageFlagsUnchangedWhereTheClauseChangesIt(t *testing.T) {
	d := carryingDraft()
	d.Criteria = append(d.Criteria, "Installers keep their own roles, unchanged")
	rows := Coverage(ledgerClauses, []DraftTicket{d}, nil)
	flags := rows[1].Flags
	if len(flags) != 1 || flags[0].Draft != "T1" || !strings.Contains(flags[0].Criterion, "unchanged") {
		t.Fatalf("flags on 1.s2 = %+v, want one from T1 naming the criterion", flags)
	}
	if f := flags[0]; f.Clause != "prd@v1#1.s2" || !strings.Contains(f.Why, `"Installers keep their own roles"`) || !strings.Contains(f.Why, "the clause changes") {
		t.Errorf("flag = %+v, want it to name the clause and say what the criterion keeps as it is", f)
	}
	if len(rows[0].Flags) != 0 {
		t.Errorf("flags on 1.s1 = %+v, want none: the criterion is about installers, not totals", rows[0].Flags)
	}
	if got := Flagged(rows); len(got) != 1 || got[0] != "prd@v1#1.s2" {
		t.Errorf("flagged = %v, want [prd@v1#1.s2]", got)
	}
}

func TestKeepsUnchanged(t *testing.T) {
	installers := "Installers are Admins or Users like everyone else."
	apply := "Apply is refused while any line on the bill fails validation."
	export := "The export adds a column for the VAT rate."
	tests := []struct {
		criterion, clause string
		want              string
	}{
		{"Installer roles stay unchanged", installers, "Installer roles"},
		{"Installers remain the same as today", installers, "Installers"},
		{"Installers keep their own roles, unchanged", installers, "Installers keep their own roles"},
		{"Installers work as today", installers, "Installers"},
		{"Installers become Admins", installers, ""},
		{"The export format is unchanged", installers, ""},
		{"Unchanged", installers, ""},
		// A criterion saying nothing changes describes the outcome it
		// builds; it does not keep the clause's subject as it is.
		{"Apply is refused with no change on any line", apply, ""},
		{"No line is changed when apply is refused, unchanged totals included", apply, ""},
		{"The export stays unchanged", export, "The export"},
		{"When a bill is saved, the export stays the same", export, "the export"},
		{"The export is unchanged for bills without VAT", apply, ""},
	}
	for _, tt := range tests {
		if got := keepsUnchanged(tt.criterion, tt.clause); got != tt.want {
			t.Errorf("keepsUnchanged(%q, %q) = %q, want %q", tt.criterion, tt.clause, got, tt.want)
		}
	}
}
