package intake

import (
	"slices"
	"testing"
)

func TestSameInSubstance(t *testing.T) {
	src := Clause{Requirement: "3", Sentence: 1, Text: "Source: the ops handbook."}
	for _, c := range []struct {
		name  string
		text  string
		label string
		want  bool
	}{
		{"case", "Source: the Ops Handbook.", "", true},
		{"spacing", "Source:  the ops\thandbook.", "", true},
		{"punctuation", "Source - the ops handbook", "", true},
		{"a word", "Source: the finance handbook.", "", false},
		{"a number", "Source: the ops handbook v2.", "", false},
		{"another label", "Source: the ops handbook.", "Scope", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := SameInSubstance(src, Clause{Requirement: "3", Sentence: 1, Label: c.label, Text: c.text}); got != c.want {
				t.Errorf("SameInSubstance(%q, %q) = %v, want %v", src.Text, c.text, got, c.want)
			}
		})
	}
}

func TestDiffSortsClausesIntoUnchangedChangedAddedAndRemoved(t *testing.T) {
	old := []Clause{
		{Requirement: "1", Sentence: 1, Text: "Users sign in."},
		{Requirement: "4.2.1", Sentence: 1, Text: "The total is the sum of lines."},
		{Requirement: "4.2.1", Sentence: 2, Label: "Scope", Text: "All tenants."},
		{Requirement: "5", Sentence: 1, Text: "Refunds are manual."},
	}
	upd := []Clause{
		{Requirement: "1", Sentence: 1, Text: "Users sign in."},
		// A sentence put in front shifts the next one; moved, it is still
		// the same words, so unchanged.
		{Requirement: "4.2.1", Sentence: 1, Text: "Totals show on the invoice."},
		{Requirement: "4.2.1", Sentence: 2, Text: "The total is the sum of lines."},
		{Requirement: "4.2.1", Sentence: 3, Label: "Scope", Text: "Paying tenants."},
		{Requirement: "6", Sentence: 1, Text: "Invoices are emailed."},
	}
	d := Diff(old, upd)
	if want := []Pair{{old[0], upd[0]}, {old[1], upd[2]}}; !slices.Equal(d.Unchanged, want) {
		t.Errorf("unchanged = %+v, want %+v", d.Unchanged, want)
	}
	if want := []Pair{{old[2], upd[3]}}; !slices.Equal(d.Changed, want) {
		t.Errorf("changed = %+v, want %+v", d.Changed, want)
	}
	if want := []Clause{upd[1], upd[4]}; !slices.Equal(d.Added, want) {
		t.Errorf("added = %+v, want %+v", d.Added, want)
	}
	if want := []Clause{old[3]}; !slices.Equal(d.Removed, want) {
		t.Errorf("removed = %+v, want %+v", d.Removed, want)
	}
}

func TestDiffOfTheSameDocumentChangesNothing(t *testing.T) {
	cs := []Clause{{Requirement: "1", Sentence: 1, Text: "A."}, {Requirement: "1", Sentence: 2, Text: "A."}}
	d := Diff(cs, cs)
	if len(d.Unchanged) != 2 || len(d.Changed)+len(d.Added)+len(d.Removed) != 0 {
		t.Errorf("Diff(same) = %+v", d)
	}
	if d.Unchanged[1].Old != cs[1] {
		t.Errorf("a repeated sentence pairs with itself, got %+v", d.Unchanged)
	}
}

// One reworded clause gives one proposed edit, to the ticket carrying it,
// and none to the tickets carrying the clauses that did not change.
func TestDraftProposesOneEditForOneRewordedClause(t *testing.T) {
	old := []Clause{
		{Requirement: "4.2.1", Sentence: 1, Text: "The total is the sum of lines."},
		{Requirement: "4.2.2", Sentence: 1, Text: "Tax is shown."},
	}
	upd := []Clause{
		{Requirement: "4.2.1", Sentence: 1, Text: "The total is the sum of lines, less discounts."},
		{Requirement: "4.2.2", Sentence: 1, Text: "Tax is shown."},
	}
	carriers := map[string][]string{
		"prd-billing@v1.3#4.2.1.s1": {"BILL-12"},
		"prd-billing@v1.3#4.2.2.s1": {"BILL-13", "BILL-14"},
	}
	got := Draft("prd-billing", "1.3", "1.4", Diff(old, upd), carriers)
	want := []Proposal{{Kind: ProposeEdit, Ticket: "BILL-12",
		OldClause: "prd-billing@v1.3#4.2.1.s1", NewClause: "prd-billing@v1.4#4.2.1.s1",
		OldText: "The total is the sum of lines.", NewText: "The total is the sum of lines, less discounts."}}
	if !slices.Equal(got, want) {
		t.Errorf("Draft = %+v\nwant %+v", got, want)
	}
}

func TestDraftProposesTicketsForNewClausesAndRemovalsForGoneOnes(t *testing.T) {
	old := []Clause{
		{Requirement: "5", Sentence: 1, Text: "Refunds are manual."},
		{Requirement: "7", Sentence: 1, Label: "Scope", Text: "EU only."},
	}
	upd := []Clause{
		{Requirement: "6", Sentence: 1, Text: "Invoices are emailed."},
		{Requirement: "7", Sentence: 1, Label: "Scope", Text: "EU and UK."},
	}
	got := Draft("prd", "1", "2", Diff(old, upd), map[string][]string{"prd@v1#5.s1": {"B-5"}})
	want := []Proposal{
		{Kind: ProposeTicket, NewClause: "prd@v2#7.s1", OldClause: "prd@v1#7.s1", OldText: "Scope: EU only.", NewText: "Scope: EU and UK."},
		{Kind: ProposeTicket, NewClause: "prd@v2#6.s1", NewText: "Invoices are emailed."},
		{Kind: ProposeRemove, Ticket: "B-5", OldClause: "prd@v1#5.s1", OldText: "Refunds are manual."},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Draft =\n%+v\nwant\n%+v", got, want)
	}
}
