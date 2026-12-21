package intake

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// c is a clause written short: requirement, sentence, label, text.
func c(req string, n int, label, text string) Clause {
	return Clause{Requirement: req, Sentence: n, Label: label, Text: text}
}

func TestMarkdownSplitsClauses(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want []Clause
	}{
		{
			name: "numbered headings, one clause per sentence, titles are not clauses",
			doc: "# Billing\n\nIntro text is not a requirement.\n\n## 4 Invoices\n\n### 4.2.1 Totals\n\n" +
				"The total is the sum of lines. Tax is added after discounts!\nIs rounding per line? No.\n",
			want: []Clause{
				c("4.2.1", 1, "", "The total is the sum of lines."),
				c("4.2.1", 2, "", "Tax is added after discounts!"),
				c("4.2.1", 3, "", "Is rounding per line?"),
				c("4.2.1", 4, "", "No."),
			},
		},
		{
			name: "abbreviations and decimals do not end a sentence",
			doc:  "## 1.1 Amounts\n\nAmounts e.g. 1.5 EUR are kept, i.e. never rounded. Done. No. Fine.\n",
			want: []Clause{
				c("1.1", 1, "", "Amounts e.g. 1.5 EUR are kept, i.e. never rounded."),
				c("1.1", 2, "", "Done."),
				c("1.1", 3, "", "No."),
				c("1.1", 4, "", "Fine."),
			},
		},
		{
			name: "numbered lines, list items and bold numbers start requirements",
			doc: "## Requirements\n\n4.2.1 The system sends invoices. It retries once.\n\n" +
				"- **4.2.2** Invoices are PDF.\n- 4.2.3. Credit notes are separate.\n",
			want: []Clause{
				c("4.2.1", 1, "", "The system sends invoices."),
				c("4.2.1", 2, "", "It retries once."),
				c("4.2.2", 1, "", "Invoices are PDF."),
				c("4.2.3", 1, "", "Credit notes are separate."),
			},
		},
		{
			name: "numbered with letters",
			doc: "### 3.1a Exports\n\nExports are CSV.\n\n### 3.2 Imports\n\nImports are checked. Each file:\n\n" +
				"a) is UTF-8. It has a header.\n(b) has no blank rows.\nc. is under 10 MB.\n",
			want: []Clause{
				c("3.1a", 1, "", "Exports are CSV."),
				c("3.2", 1, "", "Imports are checked."),
				c("3.2", 2, "", "Each file:"),
				c("3.2.a", 1, "", "is UTF-8."),
				c("3.2.a", 2, "", "It has a header."),
				c("3.2.b", 1, "", "has no blank rows."),
				c("3.2.c", 1, "", "is under 10 MB."),
			},
		},
		{
			name: "nested lists add their sentences to the requirement",
			doc: "## 5.1 Roles\n\nThere are two roles.\n\n- Admins manage users.\n  - They can invite. They can remove.\n" +
				"    1. Removal is logged.\n- Users read.\n",
			want: []Clause{
				c("5.1", 1, "", "There are two roles."),
				c("5.1", 2, "", "Admins manage users."),
				c("5.1", 3, "", "They can invite."),
				c("5.1", 4, "", "They can remove."),
				c("5.1", 5, "", "Removal is logged."),
				c("5.1", 6, "", "Users read."),
			},
		},
		{
			name: "labelled lines carry their label",
			doc: "## 8.1.6 Customers\n\nCustomers have no roles of their own.\n\n**Scope:** All tenants. Not partners.\n" +
				"Rationale: Keeps one model.\n- **Note**: Applies from v2.\n",
			want: []Clause{
				c("8.1.6", 1, "", "Customers have no roles of their own."),
				c("8.1.6", 2, "Scope", "All tenants."),
				c("8.1.6", 3, "Scope", "Not partners."),
				c("8.1.6", 4, "Rationale", "Keeps one model."),
				c("8.1.6", 5, "Note", "Applies from v2."),
			},
		},
		{
			name: "a table adds one clause per body row",
			doc:  "## 6.2 Limits\n\nLimits apply per tenant.\n\n| Plan | Seats |\n| --- | ---: |\n| Free | 3 |\n| Pro | 50 |\n",
			want: []Clause{
				c("6.2", 1, "", "Limits apply per tenant."),
				c("6.2", 2, "", "Plan: Free; Seats: 3"),
				c("6.2", 3, "", "Plan: Pro; Seats: 50"),
			},
		},
		{
			name: "an unnumbered heading ends the requirement, code is skipped",
			doc:  "## 7 Logs\n\nLogs are kept.\n\n```\nNot. A clause.\n```\n\n## Appendix\n\nNot a clause either.\n",
			want: []Clause{c("7", 1, "", "Logs are kept.")},
		},
		{
			name: "a paragraph wrapped over lines is one paragraph",
			doc:  "## 2.1 Wrap\n\nThe first sentence runs\nover two lines. The second\ndoes too.\n",
			want: []Clause{
				c("2.1", 1, "", "The first sentence runs over two lines."),
				c("2.1", 2, "", "The second does too."),
			},
		},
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

func show(cs []Clause) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString("\n  " + c.Requirement + ".s" + strconv.Itoa(c.Sentence) + " [" + c.Label + "] " + c.Text)
	}
	return b.String()
}

func TestMarkdownReadsTheVersion(t *testing.T) {
	tests := []struct{ name, doc, want string }{
		{"front matter", "---\ntitle: Billing\nversion: 1.3\n---\n# Billing\n", "1.3"},
		{"version line", "# Billing\n\nVersion: v2.0\n", "2.0"},
		{"bold version line", "# Billing\n\n**Version:** 1.8.1\n", "1.8.1"},
		{"version without colon", "# Billing\nVersion 4\n", "4"},
		{"none", "# Billing\n\nThis version is great.\n", ""},
		{"not inside code", "```\nVersion: 9\n```\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := Markdown{}.Read([]byte(tt.doc))
			if err != nil || doc.Version != tt.want {
				t.Errorf("Version = %q, %v; want %q", doc.Version, err, tt.want)
			}
		})
	}
}
