package review

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWaiverCovers(t *testing.T) {
	ci := Finding{Severity: MustFix, File: ".github/workflows/ci.yml", Rule: "tooling/CI config/no-reason",
		Summary: "changes CI config, which the ticket's criteria do not ask for, and no commit touching it says why"}
	w := WaiverOf(ci, "keep it, it wires the stub into CI", "naresh", "decision 7")
	paraphrase := Finding{Severity: MustFix, File: "internal/api/list.go", Line: 40, Summary: "the empty list handler returns 500 instead of an empty array"}
	pw := WaiverOf(paraphrase, "known, fixed in DEV-9", "naresh", "resume")
	tests := []struct {
		name string
		w    Waiver
		f    Finding
		want bool
	}{
		{"the same finding", w, ci, true},
		{"the same rule on another line", w, Finding{Severity: MustFix, File: ci.File, Line: 9, Rule: ci.Rule, Summary: "worded otherwise"}, true},
		{"another file, same rule", w, Finding{Severity: MustFix, File: ".github/workflows/release.yml", Rule: ci.Rule, Summary: ci.Summary}, false},
		{"the same file, another rule", w, Finding{Severity: MustFix, File: ci.File, Rule: "tooling/CI config/loosens", Summary: ci.Summary}, false},
		{"a reviewer's paraphrase of it", pw, Finding{Severity: MustFix, File: "internal/api/list.go", Line: 44,
			Summary: "list handler returns a 500 for an empty list rather than an empty array"}, true},
		{"another problem in the same file", pw, Finding{Severity: MustFix, File: "internal/api/list.go", Line: 12,
			Summary: "SQL query built by string concatenation allows injection"}, false},
		{"a should-fix is left as it is", w, Finding{Severity: ShouldFix, File: ci.File, Rule: ci.Rule, Summary: ci.Summary}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.w.Covers(tt.f); got != tt.want {
				t.Errorf("Covers = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWaiveDemotesOnlyWaivedFindings(t *testing.T) {
	waived := Finding{Severity: MustFix, File: "ci.yml", Rule: "r1", Summary: "CI change not asked for"}
	other := Finding{Severity: MustFix, File: "a.go", Line: 3, Summary: "nil map write"}
	got := Waive([]Finding{waived, other}, []Waiver{WaiverOf(waived, "keep the CI change", "naresh", "decision 7")})
	if got[0].Severity != ShouldFix || !IsWaived(got[0]) {
		t.Errorf("waived finding = %+v, want a should-fix marked waived", got[0])
	}
	for _, want := range []string{"waived by a person", "naresh", "decision 7", "keep the CI change", "CI change not asked for"} {
		if !strings.Contains(strings.ToLower(got[0].Summary), strings.ToLower(want)) {
			t.Errorf("waived summary %q lacks %q", got[0].Summary, want)
		}
	}
	if got[1] != other {
		t.Errorf("other finding = %+v, want it unchanged", got[1])
	}
}

func TestNamedIn(t *testing.T) {
	ci := Finding{Severity: MustFix, File: ".github/workflows/ci.yml", Summary: "CI change not asked for"}
	api := Finding{Severity: MustFix, File: "internal/api/list.go", Line: 40, Summary: "500 on empty list"}
	tests := []struct {
		name string
		note string
		open []Finding
		want []string
	}{
		{"by path", "waive the finding on .github/workflows/ci.yml, the stub needs it", []Finding{ci, api}, []string{ci.File}},
		{"by file:line", "waive internal/api/list.go:40", []Finding{ci, api}, []string{api.File}},
		{"by base name", "please waive ci.yml", []Finding{ci, api}, []string{ci.File}},
		{"the only open finding", "accept the edit, waive the finding", []Finding{ci}, []string{ci.File}},
		{"the finding, among two", "accept the edit, waive the finding", []Finding{ci, api}, nil},
		{"no waive word", "look again at ci.yml", []Finding{ci}, nil},
		{"names no open finding", "waive main.go", []Finding{ci, api}, nil},
		{"nothing open", "waive the finding", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, f := range NamedIn(tt.note, tt.open) {
				got = append(got, f.File)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("NamedIn(%q) = %v, want %v", tt.note, got, tt.want)
			}
		})
	}
}

func TestLastOpen(t *testing.T) {
	body := func(fs ...Finding) string {
		b, _ := json.Marshal(Recorded{Findings: fs})
		return string(b)
	}
	old := Finding{Severity: MustFix, File: "old.go", Summary: "fixed since"}
	open := Finding{Severity: MustFix, File: "ci.yml", Summary: "CI change"}
	note := Finding{Severity: ShouldFix, File: "b.go", Summary: "naming"}
	got := LastOpen([]string{body(old), "not json", body(open, note)})
	if len(got) != 1 || got[0] != open {
		t.Errorf("LastOpen = %+v, want only the last round's must-fix", got)
	}
}

// A ticket whose CI change the gate raises as must-fix stalls without a
// waiver, and passes with one: the reviewer is told of it, and the
// finding stays on the outcome as waived, for the pull request.
func TestGatePassesAWaivedFinding(t *testing.T) {
	setup := func(t *testing.T) Input {
		i := in(t)
		i.Base = "main"
		gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
		commitFile(t, i.Dir, ".github/workflows/ci.yml", "jobs:\n  stub:\n    steps:\n      - run: go test ./stub\n", "test: add the stub")
		return i
	}
	first, err := gate(t, &fakeAgents{t: t, reviews: []string{clean, clean, clean}}, passing()).Run(context.Background(), setup(t))
	if err != nil {
		t.Fatal(err)
	}
	open := openFindings(first.Findings)
	if first.Passed || len(open) != 1 || open[0].File != ".github/workflows/ci.yml" {
		t.Fatalf("without a waiver: outcome %+v, want the CI change held", first)
	}

	i := setup(t)
	ws := []Waiver{WaiverOf(open[0], "accept the edit, waive the finding", "naresh", "decision 7")}
	i.Waivers = func(context.Context) []Waiver { return ws }
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Passed || out.Rounds != 0 {
		t.Fatalf("with the waiver: outcome %+v, want a pass with no fix round", out)
	}
	if w := out.Waived(); len(w) != 1 || w[0].File != ".github/workflows/ci.yml" || !strings.Contains(w[0].Summary, "accept the edit") {
		t.Errorf("Waived = %+v, want the CI finding with the note", w)
	}
	if p := agents.starts[0].Prompt; !strings.Contains(p, "waived") || !strings.Contains(p, ".github/workflows/ci.yml") {
		t.Errorf("reviewer was not told of the waiver:\n%s", p)
	}
}

// A waiver covers only its own finding: another must-fix is still raised.
func TestGateStillRaisesAnotherFinding(t *testing.T) {
	waived := Finding{Severity: MustFix, File: "ci.yml", Rule: "tooling/CI config/no-reason", Summary: "CI change not asked for"}
	i := in(t)
	i.Waivers = func(context.Context) []Waiver { return []Waiver{WaiverOf(waived, "keep it", "naresh", "resume")} }
	agents := &fakeAgents{t: t, reviews: []string{mustFix, mustFix, mustFix}}
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	if open := openFindings(out.Findings); out.Passed || len(open) != 1 || open[0].File != "a.go" {
		t.Errorf("outcome = %+v, want a.go's finding still open", out)
	}
}
