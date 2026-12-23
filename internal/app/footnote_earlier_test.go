package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// earlierVersion is a version 1.0 as an earlier read kept it, and the
// requirement text of the version after it.
type earlierVersion struct {
	body string
	// requirement numbers the clauses kept of body, and kept is their text.
	requirement string
	kept        []string
	next        string
}

// A label alone on its line was joined by an earlier afm to the text below
// it and kept without a label, so only the old version's text tells which of
// its clauses were footnotes.
func TestADeltaFindsTheFootnotesOfALabelOnItsOwnLine(t *testing.T) {
	t.Parallel()
	const plain = "Lists export.\n"
	tests := map[string]earlierVersion{
		"several sentences": {"Lists export.\n\n**Source:**\nA call. A mail. A note.\n", "1",
			[]string{"Lists export.", "**Source:** A call.", "A mail.", "A note."}, plain},
		"not bold": {"Lists export.\n\nSource:\nA call. A mail.\n\nServes story:\n3.2\n", "1",
			[]string{"Lists export.", "Source: A call.", "A mail.", "Serves story: 3.2"}, plain},
		"right under its requirement": {"Lists export.\n**Source:**\nA call. A mail.\n", "1",
			[]string{"Lists export.", "**Source:** A call.", "A mail."}, plain},
		"two labels with no full stop": {"Lists export.\n\n**Source:**\nA call\n**Serves story**:\n3.2\n", "1",
			[]string{"Lists export.", "**Source:** A call **Serves story**: 3.2"}, plain},
		"a test reference below": {"Lists export.\n\nSource:\nA call\n`(tests 1)`\n", "1",
			[]string{"Lists export.", "Source: A call `(tests 1)`"}, plain},
		"nothing below": {"Lists export.\n\n**Source:**\n", "1", []string{"Lists export.", "**Source:**"}, plain},
		"under a lettered item": {"a) Lists export.\n**Source:**\nA call. A mail.\n", "1.a",
			[]string{"Lists export.", "**Source:** A call.", "A mail."}, "a) Lists export.\n"},
		"a footnote saying what a requirement says": {"Lists export.\n\nSource:\nLists export.\n", "1",
			[]string{"Lists export.", "Source: Lists export."}, plain},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			deltaFromEarlier(t, tt)
		})
	}
}

// deltaFromEarlier keeps v1.0 with a ticket carrying all its clauses, takes
// in v1.1 without its footnotes and checks nothing is left to do.
func deltaFromEarlier(t *testing.T, v earlierVersion) {
	t.Helper()
	const head = "## 1 Lists\n\n"
	b := newEpicFixture(t, noQuestions).b
	ctx := context.Background()
	clauses := make([]store.IntakeClause, len(v.kept))
	for i, text := range v.kept {
		c := intake.Clause{Requirement: v.requirement, Sentence: i + 1, Text: text}
		clauses[i] = store.IntakeClause{ID: intake.ClauseID("notes", "1.0", c),
			Requirement: c.Requirement, Sentence: c.Sentence, Text: c.Text}
	}
	old, err := b.st.CreateIntake(ctx, store.IntakeDoc{Name: "notes", Version: "1.0", Format: intake.FormatMarkdown,
		Text: "Version: 1.0\n\n" + head + v.body}, clauses)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range clauses {
		if err := b.st.SetLedger(ctx, store.LedgerEntry{Clause: c.ID, Ticket: "ABC-12", State: store.LedgerCarried}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "notes", Format: intake.FormatMarkdown, DeltaFrom: old.Version,
		Text: "Version: 1.1\n\n" + head + v.next})
	if err != nil {
		t.Fatal(err)
	}
	if d.Delta == nil || len(d.Delta.Changed)+len(d.Delta.Added)+len(d.Delta.Removed)+len(d.Delta.Proposals) != 0 {
		t.Errorf("delta = %+v; want nothing changed or proposed", d.Delta)
	}
	again, err := b.IntakeDelta(ctx, d.ID)
	if err != nil || len(again.Changed)+len(again.Added)+len(again.Removed) != 0 {
		t.Errorf("delta read again = %+v, %v; want nothing changed", again, err)
	}
	if got, err := b.st.StaleClauses(ctx, "ABC-12"); err != nil || len(got) != 0 {
		t.Errorf("stale = %+v, %v; want none", got, err)
	}
}
