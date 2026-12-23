package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket may carry a footnote an earlier afm read as a clause. The next
// version has no such clause to propose anything for, so the carrier goes
// rather than hold the ticket as stale with nothing to approve.
func TestADeltaDropsTheCarriersOfAFootnoteKeptEarlier(t *testing.T) {
	t.Parallel()
	b := newEpicFixture(t, noQuestions).b
	ctx := context.Background()
	clause := func(n int, label, text string) store.IntakeClause {
		c := intake.Clause{Requirement: "1", Sentence: n, Label: label, Text: text}
		return store.IntakeClause{ID: intake.ClauseID("notes", "1.0", c), Requirement: c.Requirement,
			Sentence: n, Label: label, Text: text}
	}
	old, err := b.st.CreateIntake(ctx, store.IntakeDoc{Name: "notes", Version: "1.0", Format: intake.FormatMarkdown},
		[]store.IntakeClause{clause(1, "", "Lists export."), clause(2, "Source", "a call.")})
	if err != nil {
		t.Fatal(err)
	}
	carry := func(ticket, id string) {
		t.Helper()
		if err := b.st.SetLedger(ctx, store.LedgerEntry{Clause: id, Ticket: ticket, State: store.LedgerCarried}); err != nil {
			t.Fatal(err)
		}
	}
	carry("ABC-12", "notes@v1.0#1.s1")
	carry("ABC-12", "notes@v1.0#1.s2")
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "notes", Format: intake.FormatMarkdown, DeltaFrom: old.Version,
		Text: "Version: 1.1\n\n## 1 Lists\n\nLists export.\n\n**Source:** a mail.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Delta == nil || len(d.Delta.Changed)+len(d.Delta.Added)+len(d.Delta.Removed)+len(d.Delta.Proposals) != 0 {
		t.Errorf("delta = %+v; want nothing changed or proposed", d.Delta)
	}
	stale := func(ticket string) {
		t.Helper()
		if got, err := b.st.StaleClauses(ctx, ticket); err != nil || len(got) != 0 {
			t.Errorf("%s stale = %+v, %v; want none", ticket, got, err)
		}
	}
	stale("ABC-12")
	// Coming to carry the old footnote after the newer version does no better.
	carry("ABC-13", "notes@v1.0#1.s2")
	if _, err := b.catchUp(ctx, "ABC-13", "notes@v1.0#1.s2"); err != nil {
		t.Fatal(err)
	}
	stale("ABC-13")
}
