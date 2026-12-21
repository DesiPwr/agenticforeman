package naming

import (
	"strings"
	"testing"
)

func TestFrom(t *testing.T) {
	tests := []struct {
		name       string
		title      string
		ch         Change
		typ, scope string
	}{
		{name: "XY-4166: test files in two modules, commits disagree", title: "Fix core-services main: flaky tests",
			ch:  Change{Commits: []string{"test(orbit): pin the clock", "test(utils): seed the random source"}, Files: []string{"orbit/clock_test.go", "utils/rand_test.go"}},
			typ: "test", scope: "orbit"},
		{name: "commits agree on a scope", title: "Keep the badge",
			ch:  Change{Commits: []string{"feat(unlock): keep it", "test(unlock): cover it"}, Files: []string{"lock/a.go", "lock/a_test.go"}},
			typ: "feat", scope: "unlock"},
		{name: "files name the scope, the module with most files", title: "Add the thing",
			ch:  Change{Commits: []string{"wip"}, Files: []string{"api/a.go", "web/b.ts", "web/c.ts"}},
			typ: "feat", scope: "web"},
		{name: "a container directory gives way to the module in it", title: "Add the thing",
			ch:  Change{Files: []string{"internal/naming/naming.go", "internal/naming/fill.go"}},
			typ: "feat", scope: "naming"},
		{name: "a fix is fix", title: "Fix the PR title",
			ch:  Change{Files: []string{"internal/ship/ship.go"}},
			typ: "fix", scope: "ship"},
		{name: "test files only are test", title: "Cover the parser",
			ch:  Change{Files: []string{"tests/parse_test.py", "tests/app/parser.test.ts"}},
			typ: "test", scope: "tests"},
		{name: "commits agree on a type", title: "Fix the docs",
			ch:  Change{Commits: []string{"docs(readme): say it", "docs: and this"}, Files: []string{"README.md"}},
			typ: "docs", scope: "xy"},
		{name: "merge commits do not count", title: "Keep it",
			ch:  Change{Commits: []string{"Merge branch 'main' into afm/xy-4166", "test(orbit): pin it"}, Files: []string{"orbit/a_test.go"}},
			typ: "test", scope: "orbit"},
		{name: "nothing changed: the title's own fields", title: "fix(unlock): Keep it",
			typ: "fix", scope: "unlock"},
		{name: "prose title, nothing changed: the key's project", title: "Keep it", typ: "feat", scope: "xy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse("XY-4166", tt.title).From(tt.ch).Filled()
			if got.Type != tt.typ || got.Scope != tt.scope {
				t.Errorf("type %q scope %q, want %q and %q", got.Type, got.Scope, tt.typ, tt.scope)
			}
		})
	}
}

func TestPRTitleFor(t *testing.T) {
	shapes := Shapes{Title: "{type}({scope}): {KEY} {summary}", Branch: "{type}/{KEY}-{slug}"}
	ch := Change{Commits: []string{"test(orbit): pin the clock", "test(utils): seed it"}, Files: []string{"orbit/clock_test.go", "utils/rand_test.go"}}
	got, err := shapes.PRTitleFor("XY-4166", "Fix core-services main: flaky tests", ch)
	if err != nil || got != "test(orbit): XY-4166 Fix core-services main: flaky tests" {
		t.Errorf("PRTitleFor = %q, %v", got, err)
	}
}

// The squash merge's commit takes its type and scope from the change, as
// the pull request's title does.
func TestSquashSubjectFromTheChange(t *testing.T) {
	shapes := Shapes{Title: "{type}({scope}): {KEY} {summary}", Commit: "{type}({scope}): {summary} ({KEY})"}
	ch := Change{Commits: []string{"test(orbit): pin the clock", "test(utils): seed it"}, Files: []string{"orbit/clock_test.go", "utils/rand_test.go"}}
	const title = "Fix core-services main: flaky tests"
	if got, want := shapes.SquashSubject("XY-4166", title, 1797, ch), "test(orbit): Fix core-services main: flaky tests (XY-4166)"; got != want {
		t.Errorf("SquashSubject = %q, want %q", got, want)
	}
	if got, want := (Shapes{Title: shapes.Title}).SquashSubject("XY-4166", title, 1797, ch), "test(orbit): XY-4166 Fix core-services main: flaky tests (#1797)"; got != want {
		t.Errorf("SquashSubject with no commit shape = %q, want %q", got, want)
	}
}

// the subject afm commits a ticket's work under is the commit
// shape, filled from the change as a pull request title is, and always in
// that shape.
func TestCommitSubjectFromTheChange(t *testing.T) {
	shapes := Shapes{Commit: "{type}({scope}): {summary} ({KEY})"}
	tests := []struct {
		name, title string
		ch          Change
		want        string
	}{
		{"scope from the files", "ORBIT LookUp", Change{Files: []string{"orbit/lookup.go"}}, "feat(orbit): ORBIT LookUp (XY-5049)"},
		{"type and scope from the commits", "ORBIT LookUp", Change{Commits: []string{"fix(orbit): read it (XY-5049)"}, Files: []string{"orbit/a.go"}},
			"fix(orbit): ORBIT LookUp (XY-5049)"},
		{"no change takes the project", "ORBIT LookUp", Change{}, "feat(xy): ORBIT LookUp (XY-5049)"},
		{"an empty title", "", Change{}, "feat(xy): untitled (XY-5049)"},
	}
	for _, tt := range tests {
		got := shapes.CommitSubject("XY-5049", tt.title, tt.ch)
		if got != tt.want || !shapes.CommitMatches("XY-5049", got) {
			t.Errorf("%s: CommitSubject = %q, want %q in the shape", tt.name, got, tt.want)
		}
	}
}

func TestNoEmptyPlaceholder(t *testing.T) {
	shapes := Shapes{Title: "{type}({scope}): {KEY} {summary}", Branch: "{type}/{scope}/{KEY}-{slug}", Commit: "{type}({scope}): {summary} ({KEY})"}
	for _, title := range []string{"", "Keep it", "fix: Keep it", "fix(): Keep it", "fix(a(b): Keep  it", "   ", "!!!"} {
		pr, err := shapes.PRTitleFor("XY-12", title, Change{})
		if err != nil || !shapes.TitleMatches("XY-12", pr) || strings.Contains(pr, "()") || strings.Contains(pr, "  ") {
			t.Errorf("title %q: PR title %q, %v", title, pr, err)
		}
		if b := shapes.BranchName("XY-12", title); !shapes.BranchMatches("XY-12", b) || strings.Contains(b, "//") || strings.HasSuffix(b, "-") {
			t.Errorf("title %q: branch %q", title, b)
		}
		if c := shapes.SquashSubject("XY-12", title, 3, Change{}); strings.Contains(c, "()") || strings.Contains(c, ": (") {
			t.Errorf("title %q: squash subject %q", title, c)
		}
	}
}

func TestTitleMatches(t *testing.T) {
	shapes := Shapes{Title: "{type}({scope}): {KEY} {summary}"}
	tests := []struct {
		title string
		want  bool
	}{
		{title: "test(orbit): XY-4166 Fix it", want: true},
		{title: "feat: XY-4166 Fix it"},
		{title: "feat(): XY-4166 Fix it"},
		{title: "feat(orbit): XY-4166 "},
		{title: "feat(orbit): XY-4166  Fix it"},
		{title: "feat(orbit):  XY-4166 Fix it"},
		{title: "feat(orbit): XY-9 Fix it"},
	}
	for _, tt := range tests {
		if got := shapes.TitleMatches("XY-4166", tt.title); got != tt.want {
			t.Errorf("TitleMatches(%q) = %v, want %v", tt.title, got, tt.want)
		}
	}
	if !(Shapes{}).TitleMatches("DEV-7", "Keep it (DEV-7)") || (Shapes{}).TitleMatches("DEV-7", " (DEV-7)") {
		t.Error("afm's own title shape: want a title before the key")
	}
}

func TestBranchMatches(t *testing.T) {
	shapes := Shapes{Branch: "{type}/{KEY}-{slug}"}
	tests := []struct {
		branch string
		want   bool
	}{
		{branch: "fix/XY-12-keep-it", want: true},
		{branch: "fix/XY-12-"},
		{branch: "/XY-12-keep-it"},
		{branch: "fix/XY-12-keep--it"},
	}
	for _, tt := range tests {
		if got := shapes.BranchMatches("XY-12", tt.branch); got != tt.want {
			t.Errorf("BranchMatches(%q) = %v, want %v", tt.branch, got, tt.want)
		}
	}
	if !(Shapes{}).BranchMatches("DEV-7", "afm/dev-7-keep-it") || (Shapes{}).BranchMatches("DEV-7", "afm/dev-7-") {
		t.Error("afm's own branch shape")
	}
}
