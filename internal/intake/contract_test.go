package intake

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var testClauses = []IndexedClause{
	{ID: "prd@v1#1.s1", Requirement: "1", Sentence: 1, Text: "Totals show net, tax and gross."},
	{ID: "prd@v1#1.s2", Requirement: "1", Sentence: 2, Text: "Totals round to cents."},
	{ID: "prd@v1#2.s1", Requirement: "2", Sentence: 1, Text: "Exports are out of scope."},
}

const goodQuestions = `{
  "answered": [{"question": "Is there an invoices table?", "answer": "Yes", "source": "db/schema.sql:12"}],
  "questions": [{"id": "Q1", "question": "Round half up or half even?", "owner": "product",
    "options": ["Half up", "Half even"], "recommended": 1, "clauses": ["prd@v1#1.s2"], "tracker_key": "XY-4037"}]
}`

const goodDrafts = `{"tickets": [
  {"id": "T1", "title": "Money type", "kind": "foundation", "repo": "api", "size": "S", "criteria": ["Rounds to cents"], "clauses": ["prd@v1#1.s2"]},
  {"id": "T2", "title": "Show totals", "kind": "consumer", "repo": "web", "size": "M", "criteria": ["Shows net, tax and gross"],
   "clauses": ["prd@v1#1.s1"], "depends_on": ["T1"]}
]}`

const goodLedger = `{"clauses": [
  {"clause": "prd@v1#1.s1", "status": "carried", "tickets": ["T2"]},
  {"clause": "prd@v1#1.s2", "status": "carried", "tickets": ["T1"]},
  {"clause": "prd@v1#2.s1", "status": "nothing_to_build", "reason": "out of scope"}
]}`

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadQuestions(t *testing.T) {
	tests := []struct {
		name, text, want string
	}{
		{"good", goodQuestions, ""},
		{"no file", "", `questions.json`},
		{"not json", "{", "questions.json"},
		{"no answered", `{"questions": []}`, `"answered"`},
		{"no owner", `{"answered": [], "questions": [{"id": "Q1", "question": "Why?", "options": ["a", "b"], "recommended": 1}]}`,
			`questions[0]: no "owner"`},
		{"one option", `{"answered": [], "questions": [{"id": "Q1", "question": "Why?", "owner": "po", "options": ["a"], "recommended": 1}]}`,
			`questions[0]: "options"`},
		{"no recommendation", `{"answered": [], "questions": [{"id": "Q1", "question": "Why?", "owner": "po", "options": ["a", "b"]}]}`,
			`questions[0]: "recommended"`},
		{"answer without source", `{"answered": [{"question": "Q?", "answer": "A"}], "questions": []}`,
			`answered[0]: no "source"`},
		{"unknown clause", `{"answered": [], "questions": [{"id": "Q1", "question": "Why?", "owner": "po", "options": ["a", "b"], "recommended": 2, "clauses": ["x"]}]}`,
			`unknown clause "x"`},
		{"tracker key with a space", `{"answered": [], "questions": [{"id": "Q1", "question": "Why?", "owner": "po", "options": ["a", "b"], "recommended": 2, "tracker_key": "XY 4037"}]}`,
			`questions[0]: "tracker_key"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			if tt.text != "" {
				files[QuestionsFile] = tt.text
			}
			q, err := ReadQuestions(writeFiles(t, files), testClauses)
			checkErr(t, err, tt.want)
			if tt.want == "" && (len(q.Questions) != 1 || q.Questions[0].Owner != "product" || q.Questions[0].TrackerKey != "XY-4037" || len(q.Answered) != 1) {
				t.Errorf("questions = %+v", q)
			}
		})
	}
}

func TestReadDraft(t *testing.T) {
	tests := []struct {
		name, drafts, ledger, want string
	}{
		{"good", goodDrafts, goodLedger, ""},
		{"no drafts", "", goodLedger, "drafts.json"},
		{"no ledger", goodDrafts, "", "ledger.json"},
		{"no tickets", `{}`, goodLedger, `no "tickets"`},
		{"no criteria", `{"tickets": [{"id": "T1", "title": "x", "kind": "consumer", "repo": "api", "clauses": ["prd@v1#1.s1"]}]}`, goodLedger,
			`tickets[0]: no "criteria"`},
		{"bad kind", `{"tickets": [{"id": "T1", "title": "x", "kind": "big", "repo": "api", "criteria": ["c"], "clauses": ["prd@v1#1.s1"]}]}`, goodLedger,
			`tickets[0]: "kind"`},
		{"unknown dependency", strings.Replace(goodDrafts, `["T1"]`, `["T9"]`, 1), goodLedger, `unknown ticket "T9"`},
		{"duplicate id", strings.Replace(goodDrafts, `"id": "T2"`, `"id": "T1"`, 1), goodLedger, `"T1" twice`},
		{"clause twice", goodDrafts, strings.Replace(goodLedger, `"prd@v1#2.s1"`, `"prd@v1#1.s1"`, 1), `clause "prd@v1#1.s1" twice`},
		{"no size", strings.Replace(goodDrafts, `"size": "S", `, ``, 1), goodLedger, `tickets[0]: "size"`},
		{"bad size", strings.Replace(goodDrafts, `"size": "S"`, `"size": "XL"`, 1), goodLedger, `tickets[0]: "size"`},
		{"carried by a ticket not citing it", goodDrafts, strings.Replace(goodLedger, `["T2"]`, `["T1"]`, 1),
			`clauses[0]: ticket "T1" does not cite it`},
		{"carried by nothing", goodDrafts, strings.Replace(goodLedger, `"tickets": ["T2"]`, `"tickets": []`, 1), `clauses[0]: carried but no "tickets"`},
		{"carried by unknown", goodDrafts, strings.Replace(goodLedger, `["T2"]`, `["T7"]`, 1), `unknown ticket "T7"`},
		{"deferred without reason", goodDrafts, strings.Replace(goodLedger, `"nothing_to_build", "reason": "out of scope"`, `"deferred"`, 1),
			`clauses[2]: no "reason"`},
		{"bad status", goodDrafts, strings.Replace(goodLedger, `"nothing_to_build"`, `"maybe"`, 1), `clauses[2]: "status"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			if tt.drafts != "" {
				files[DraftsFile] = tt.drafts
			}
			if tt.ledger != "" {
				files[LedgerFile] = tt.ledger
			}
			d, l, err := ReadDraft(writeFiles(t, files), testClauses)
			checkErr(t, err, tt.want)
			if tt.want == "" && (len(d.Tickets) != 2 || len(l.Clauses) != 3 || d.Tickets[1].DependsOn[0] != "T1") {
				t.Errorf("drafts = %+v, ledger = %+v", d, l)
			}
		})
	}
}

// A clause the ledger leaves out is not malformed output: it is an
// uncarried clause, which the ledger then lists and blocks on, and a person
// can mark.
func TestReadDraftKeepsALeftOutClauseAsUncarried(t *testing.T) {
	ledger := strings.Replace(goodLedger, `,
  {"clause": "prd@v1#2.s1", "status": "nothing_to_build", "reason": "out of scope"}`, "", 1)
	d, l, err := ReadDraft(writeFiles(t, map[string]string{DraftsFile: goodDrafts, LedgerFile: ledger}), testClauses)
	if err != nil {
		t.Fatalf("ReadDraft: %v", err)
	}
	if got := Uncarried(Coverage(testClauses, d.Tickets, l.Clauses)); len(got) != 1 || got[0] != "prd@v1#2.s1" {
		t.Errorf("uncarried = %v, want [prd@v1#2.s1]", got)
	}
}

// A drafting skill's whole ticket reaches afm: its description, and each
// dependency with the interface it runs through. Both are optional, and a
// dependency may still be a bare id.
func TestReadDraftCarriesDescriptionAndDependencyReasons(t *testing.T) {
	third := `"clauses": ["prd@v1#1.s2"]}, {"id": "T3", "title": "Table", "kind": "foundation", "repo": "api", "size": "S", "criteria": ["c"], "clauses": ["prd@v1#1.s2"]}`
	tests := []struct {
		name, drafts string
		desc         string
		deps         []string
		reasons      map[string]string
	}{
		{"without either", goodDrafts, "", []string{"T1"}, nil},
		{"with both", strings.Replace(goodDrafts, `"depends_on": ["T1"]`,
			`"description": "## Story\n\nAs a buyer, I want totals.", "depends_on": [{"id": "T1", "reason": "the Money type"}]`, 1),
			"## Story\n\nAs a buyer, I want totals.", []string{"T1"}, map[string]string{"T1": "the Money type"}},
		{"bare and reasoned mixed", strings.Replace(strings.Replace(goodDrafts, `"depends_on": ["T1"]`,
			`"depends_on": ["T1", {"id": "T3", "reason": "the invoices table"}]`, 1), `"clauses": ["prd@v1#1.s2"]}`, third, 1),
			"", []string{"T1", "T3"}, map[string]string{"T3": "the invoices table"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, err := ReadDraft(writeFiles(t, map[string]string{DraftsFile: tt.drafts, LedgerFile: goodLedger}), testClauses)
			if err != nil {
				t.Fatalf("ReadDraft: %v", err)
			}
			got := d.Tickets[slices.IndexFunc(d.Tickets, func(t DraftTicket) bool { return t.ID == "T2" })]
			if got.Description != tt.desc || !slices.Equal(got.DependsOn, tt.deps) || !maps.Equal(got.Reasons, tt.reasons) {
				t.Errorf("ticket = %+v, want description %q, depends on %v, reasons %v", got, tt.desc, tt.deps, tt.reasons)
			}
		})
	}
}

func TestReadDraftRejectsABadDependency(t *testing.T) {
	for name, dep := range map[string]string{"no id": `{"reason": "x"}`, "a number": `7`} {
		t.Run(name, func(t *testing.T) {
			drafts := strings.Replace(goodDrafts, `"depends_on": ["T1"]`, `"depends_on": [`+dep+`]`, 1)
			_, _, err := ReadDraft(writeFiles(t, map[string]string{DraftsFile: drafts, LedgerFile: goodLedger}), testClauses)
			checkErr(t, err, "depends_on")
		})
	}
}

// The contract tells a skill where the rest of its ticket goes.
func TestContractNamesTheWholeTicket(t *testing.T) {
	for _, want := range []string{"`description`", "every part of its ticket that is not a title, criterion, clause or dependency", `"reason"`} {
		if !strings.Contains(contractText, want) {
			t.Errorf("contract.md does not say %q", want)
		}
	}
}

func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		return
	}
	if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want ErrMalformed naming %q", err, want)
	}
}
