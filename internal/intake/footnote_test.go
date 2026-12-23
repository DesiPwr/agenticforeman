package intake

import (
	"slices"
	"testing"
)

const exportDoc = "## Exports\n\n**2.1** A visitor can export the list. It is CSV.\n" +
	"**Source:** *(asked by the product owner, 2026-01-05. Confirmed later.)*\n" +
	"**Serves story:** 3.2\n\n`(tests 2.1, 2.2)`\n\n**Scope:** All tenants.\n"

func TestMarkdownReadsNoClauseFromFootnotes(t *testing.T) {
	exports := []Clause{
		c("2.1", 1, "", "A visitor can export the list."),
		c("2.1", 2, "", "It is CSV."),
		c("2.1", 3, "Scope", "All tenants."),
	}
	one := []Clause{c("1.1", 1, "", "Lists export.")}
	tests := []struct {
		name string
		doc  string
		want []Clause
	}{
		{"source, story and test reference", exportDoc, exports},
		{"a wrapped source paragraph", "## 1.1 X\n\nLists export.\n\nSource: a call\nwith the owner. And a mail.\n", one},
		{"a label on its own line", "## 1.1 X\n\nLists export.\n\n**Source:**\nA call. A mail.\n\n**Serves story**:\n3.2\n", one},
		{"a label on its own line right under its requirement",
			"## 1.1 X\n\nLists export.\n**Source:**\nA call. A mail.\n", one},
		{"a plain label on its own line right under its requirement",
			"## 1.1 X\n\nLists export.\nServes story:\n3.2\n", one},
		{"a test reference right under its requirement", "## 1.1 X\n\nLists export\n`(test 1.1)`\n",
			[]Clause{c("1.1", 1, "", "Lists export")}},
		{"a test reference as a list item", "## 1.1 X\n\nLists export.\n\n- `(tests 1.1)`\n", one},
		{"a test reference after a sentence", "## 1.1 X\n\nLists export. `(tests 1.1)`\n", one},
		{"a reference within a sentence stays", "## 1.1 X\n\nLists export `(tests 1.1)` daily.\n",
			[]Clause{c("1.1", 1, "", "Lists export `(tests 1.1)` daily.")}},
		{"other code in parentheses stays", "## 1.1 X\n\n`(admin, user)`\n", []Clause{c("1.1", 1, "", "`(admin, user)`")}},
		{"a table column named source stays", "## 1.1 X\n\n| Source | Seats |\n| --- | --- |\n| web | 3 |\n",
			[]Clause{c("1.1", 1, "", "Source: web; Seats: 3")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := Markdown{}.Read([]byte(tt.doc))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(doc.Clauses, tt.want) {
				t.Errorf("clauses:\n got %s\nwant %s", show(doc.Clauses), show(tt.want))
			}
		})
	}
}

// A version taken in by an earlier afm kept its footnotes as clauses; they
// are no part of what a later version adds, changes or removes.
func TestDiffIgnoresFootnotesKeptByAnEarlierRead(t *testing.T) {
	old := []Clause{
		c("2.1", 1, "", "A visitor can export the list."),
		c("2.1", 2, "Source", "*(asked by the product owner)*"),
		c("2.1", 3, "Serves story", "3.2"),
		c("2.1", 4, "", "`(tests 2.1, 2.2)`"),
		c("2.1", 5, "Scope", "All tenants."),
	}
	upd := []Clause{
		c("2.1", 1, "", "A visitor can export the list."),
		c("2.1", 2, "Scope", "All tenants."),
	}
	for name, d := range map[string]Delta{"old to new": Diff(old, upd), "new to old": Diff(upd, old)} {
		if len(d.Unchanged) != 2 || len(d.Changed)+len(d.Added)+len(d.Removed) != 0 {
			t.Errorf("%s: Diff = %+v; want two unchanged and nothing else", name, d)
		}
	}
}
