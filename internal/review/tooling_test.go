package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolingFindings(t *testing.T) {
	added := func(f string, lines ...string) toolingChange { return toolingChange{File: f, Added: lines} }
	tests := []struct {
		name     string
		changes  []toolingChange
		criteria string
		names    codeNames
		want     []string // files flagged must-fix, in order
		allowed  []string // files given an allowed note, in order
	}{
		{name: "code only", changes: []toolingChange{added("main.go", "x"), added("docs/design.md", "y")}, criteria: "* it works"},
		{name: "a Makefile with no reason stated", changes: []toolingChange{added("Makefile", "swagger-orbit:")}, criteria: "* it works",
			want: []string{"Makefile"}},
		{name: "a nested makefile and an include with no reason", changes: []toolingChange{added("svc/makefile", "a:"), added("build/rules.mk", "b:")},
			criteria: "* it works", want: []string{"svc/makefile", "build/rules.mk"}},
		{name: "CI config with no reason", changes: []toolingChange{added(".github/workflows/ci.yaml", "- run: go test ./orbit/..."),
			added(".gitlab-ci.yml", "x"), added(".circleci/config.yml", "y")},
			criteria: "* it works", want: []string{".github/workflows/ci.yaml", ".gitlab-ci.yml", ".circleci/config.yml"}},
		{name: "linter config with no reason", changes: []toolingChange{added(".golangci.yml", "x"), added("web/.eslintrc.json", "x"),
			added("web/eslint.config.js", "x"), added("ruff.toml", "x")},
			criteria: "* it works", want: []string{".golangci.yml", "web/.eslintrc.json", "web/eslint.config.js", "ruff.toml"}},
		{name: "a README with no reason", changes: []toolingChange{added("README.md", "x"), added("svc/readme.txt", "y")}, criteria: "* it works",
			want: []string{"README.md", "svc/readme.txt"}},
		{name: "the criteria ask for a Makefile target", changes: []toolingChange{added("Makefile", "e2e:")}, criteria: "* add a `make e2e` target to the Makefile"},
		{name: "the criteria ask for CI", changes: []toolingChange{added(".github/workflows/ci.yaml", "x")}, criteria: "* CI runs the race tests"},
		{name: "the criteria ask for a README row", changes: []toolingChange{added("README.md", "x")}, criteria: "* the README lists the flag"},
		{name: "the criteria ask for lint config", changes: []toolingChange{added(".golangci.yml", "x")}, criteria: "* the linter refuses naked returns"},
		{name: "a word inside another is not asking", changes: []toolingChange{added(".github/workflows/ci.yaml", "x")}, criteria: "* decide in a special case",
			want: []string{".github/workflows/ci.yaml"}},

		// A new module's target and CI step, extending the repo's own setup
		// with the reason stated, pass with a note saying which rule decided.
		{name: "a new module's Makefile target", criteria: "* ORBIT's API docs are generated", changes: []toolingChange{{
			File: "Makefile", Added: []string{"swagger-orbit:", "\tswag init -d orbit", "swagger: swagger-platform swagger-orbit"},
			Removed: []string{"swagger: swagger-platform"}, Messages: "build(orbit): add swagger-orbit Makefile target like platform's"}},
			allowed: []string{"Makefile"}},
		{name: "a new module's CI step", criteria: "* chargeback is tested", changes: []toolingChange{{
			File: ".github/workflows/ci.yaml", Added: []string{"      - run: go test ./chargeback/..."},
			Messages: "ci(chargeback): run the chargeback tests in CI as for each module"}},
			allowed: []string{".github/workflows/ci.yaml"}},
		{name: "a new module's README row", criteria: "* chargeback is documented", changes: []toolingChange{{
			File: "README.md", Added: []string{"| chargeback | refunds |"}, Removed: []string{"old row"},
			Messages: "docs(readme): list the chargeback module"}},
			allowed: []string{"README.md"}},

		// Changes for afm's checks, or beyond adding to the repo's own steps.
		{name: "make lint added for afm's checks", criteria: "* it works", changes: []toolingChange{{
			File: "Makefile", Added: []string{"lint:", "\tgolangci-lint run"}, Messages: "build: add a make lint target to the Makefile"}},
			want: []string{"Makefile"}},
		{name: "a check loosened", criteria: "* it works", changes: []toolingChange{{
			File: ".github/workflows/ci.yaml", Added: []string{"        continue-on-error: true"}, Messages: "ci: tolerate flaky CI"}},
			want: []string{".github/workflows/ci.yaml"}},
		{name: "a linter skipped", criteria: "* it works", changes: []toolingChange{{
			File: ".golangci.yml", Added: []string{"  exclude-dirs: [orbit]"}, Messages: "chore: quiet the linter"}},
			want: []string{".golangci.yml"}},
		{name: "an existing CI step changed", criteria: "* it works", changes: []toolingChange{{
			File: ".github/workflows/ci.yaml", Added: []string{"      - run: go test ./..."}, Removed: []string{"      - run: go test -race ./..."},
			Messages: "ci: speed up CI"}},
			want: []string{".github/workflows/ci.yaml"}},

		// Keeping the repo's own CI in step with the ticket's code: ORBIT's CI
		// greps for a passing test by name, and a ticket that replaces the
		// test must re-pin the grep and its comment in the same branch.
		{name: "CI re-pinned from a removed test to its replacement", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{repin("TestOld", "TestNew", "")}, allowed: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned from a moved package to its new path", criteria: "* it works", names: renamed("internal/old", "internal/new"),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{"      - run: go test -race ./internal/old/..."},
				Added: []string{"      - run: go test -race ./internal/new/..."}, Messages: "ci(store): re-pin CI to the moved package"}},
			allowed: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned to a test the ticket does not add", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{repin("TestOld", "TestOther", "")}, want: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned from a test the ticket keeps", criteria: "* it works", names: renamed("TestGone", "TestNew"),
			changes: []toolingChange{repin("TestKept", "TestNew", "")}, want: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned and weakened", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{repin("TestOld", "TestNew", " || true")}, want: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned and its race flag dropped", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{"      - run: go test -race -run TestOld ./store"},
				Added: []string{"      - run: go test -run TestNew ./store"}, Messages: "ci(store): re-pin CI's grep"}},
			want: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned and its earlier check made not to count", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{"      - run: make check && go test -run TestOld ./store"},
				Added: []string{"      - run: make check; go test -run TestNew ./store"}, Messages: "ci(store): re-pin CI's grep"}},
			want: []string{".github/workflows/ci.yaml"}},
		{name: "CI's check for a removed test deleted", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{grepFor("TestOld")},
				Messages: "ci(store): drop CI's grep for TestOld"}}, want: []string{".github/workflows/ci.yaml"}},

		// a re-pin may also change the wording of a quoted message,
		// such as the ticket key in its error line, but nothing outside it.
		{name: "CI re-pinned with its error message's ticket key changed", criteria: "* it works", names: renamed(xy4061Old, xy4061New),
			changes: []toolingChange{xy4061(passGrep(xy4061Old), passGrep(xy4061New))}, allowed: []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned with its message changed and a flag dropped", criteria: "* it works", names: renamed(xy4061Old, xy4061New),
			changes: []toolingChange{xy4061(passGrep(xy4061Old), strings.Replace(passGrep(xy4061New), "grep -q", "grep", 1))},
			want:    []string{".github/workflows/ci.yaml"}},
		{name: "CI re-pinned with a flag dropped inside a quoted command", criteria: "* it works", names: renamed("TestOld", "TestNew"),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{`      - run: bash -c "go test -race -run TestOld ./store"`},
				Added: []string{`      - run: bash -c "go test -run TestNew ./store"`}, Messages: "ci(store): re-pin CI's grep"}},
			want: []string{".github/workflows/ci.yaml"}},
		{name: "CI's error message changed with no name swapped", criteria: "* it works", names: renamed(xy4061Old, xy4061New),
			changes: []toolingChange{{File: ".github/workflows/ci.yaml", Removed: []string{failEcho(xy4061Old, "XY-2082")},
				Added: []string{failEcho(xy4061Old, "XY-4061")}, Messages: "ci(store): re-key CI's error message"}},
			want: []string{".github/workflows/ci.yaml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := toolingFindings(tt.changes, tt.criteria, []string{"lint", "test"}, tt.names)
			wantFiles(t, "must-fix", bySeverity(got, MustFix), tt.want)
			notes := bySeverity(got, ShouldFix)
			wantFiles(t, "note", notes, tt.allowed)
			for _, f := range notes {
				if !strings.HasPrefix(f.Summary, toolingAllowed) || !strings.Contains(f.Summary, "narrower rule") {
					t.Errorf("note %+v does not name the narrower rule", f)
				}
			}
		})
	}
}

// renamed is the names a ticket's code removes and adds when it replaces
// one name with another.
func renamed(old, repl string) codeNames {
	return codeNames{gone: map[string]bool{old: true}, added: map[string]bool{repl: true}}
}

func grepFor(test string) string {
	return "      - run: go test ./store/... -run '^" + test + "$' -v | grep -q -- '--- PASS: " + test + "'"
}

// repin is a CI change that moves its grep for a passing test, and the
// comment above it, from old to repl, with tail added to the new grep.
func repin(old, repl, tail string) toolingChange {
	return toolingChange{File: ".github/workflows/ci.yaml",
		Removed:  []string{"      # " + old + " guards the rule. A deliberate rename means re-pinning this grep in the same PR.", grepFor(old)},
		Added:    []string{"      # " + repl + " guards the rule. A deliberate rename means re-pinning this grep in the same PR.", grepFor(repl) + tail},
		Messages: "ci(store): re-pin CI's grep from " + old + " to " + repl}
}

const (
	xy4061Old = "TestGormRepository_Open_RefusesASecondOpenCaseOnOneStatement"
	xy4061New = "TestGormRepository_Open_RefusesASecondOpenCasePerStatement"
)

func passGrep(test string) string {
	return "          if ! grep -q '^--- PASS: " + test + "' out.txt; then"
}

func failEcho(test, key string) string {
	return `            echo "::error::` + test + ` did not pass. It guards the one open case rule (` + key + `); re-pin this check if it was renamed."`
}

// xy4061 is a CI change: its grep line from oldGrep to newGrep, and
// its error line re-pinned with the ticket key in its message changed.
func xy4061(oldGrep, newGrep string) toolingChange {
	return toolingChange{File: ".github/workflows/ci.yaml",
		Removed:  []string{oldGrep, failEcho(xy4061Old, "XY-2082")},
		Added:    []string{newGrep, failEcho(xy4061New, "XY-4061")},
		Messages: "ci(store): re-pin CI's check to the replacement test"}
}

func bySeverity(fs []Finding, s Severity) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Severity == s {
			out = append(out, f)
		}
	}
	return out
}

func wantFiles(t *testing.T, kind string, got []Finding, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s findings = %+v, want files %q", kind, got, want)
	}
	for i, f := range got {
		if f.File != want[i] {
			t.Errorf("%s %d = %+v, want one on %s", kind, i, f, want[i])
		}
	}
}

// Each finding names which kind of change it found: one made for afm's
// checks, one that keeps the repo's setup in step with the ticket's code,
// or neither; a must-fix quotes the line and says why, so the builder knows
// what to undo.
func TestToolingFindingsSayWhy(t *testing.T) {
	afm, neither := "to make afm's checks run or pass", "neither extends the repo's setup for the code the ticket adds nor keeps it in step"
	tests := []struct {
		name     string
		change   toolingChange
		severity Severity
		want     []string
	}{
		{name: "afm's target", change: toolingChange{File: "Makefile", Added: []string{"test: lint"}, Messages: "Makefile"},
			severity: MustFix, want: []string{`"test"`, afm}},
		{name: "loosened", change: toolingChange{File: "Makefile", Added: []string{"\tgo test ./... || true"}, Messages: "Makefile"},
			severity: MustFix, want: []string{"loosens", `"go test ./... || true"`, afm}},
		{name: "changed", change: toolingChange{File: "Makefile", Removed: []string{"\tgo vet ./..."}, Messages: "Makefile"},
			severity: MustFix, want: []string{`"go vet ./..."`, neither}},
		{name: "deleted check", change: toolingChange{File: ".github/workflows/ci.yaml", Removed: []string{grepFor("TestOld")}, Messages: "ci: drop it"},
			severity: MustFix, want: []string{"TestOld", neither, "no name the ticket's code adds, renames or removes"}},
		{name: "no reason", change: toolingChange{File: "Makefile", Added: []string{"orbit:"}, Messages: "feat: orbit"},
			severity: MustFix, want: []string{"state why"}},
		{name: "re-pinned", change: repin("TestOld", "TestNew", ""),
			severity: ShouldFix, want: []string{"in step with the ticket's code", `re-pins "TestOld" to "TestNew"`}},
		{name: "extended", change: toolingChange{File: ".github/workflows/ci.yaml", Added: []string{"      - run: go test ./orbit/..."}, Messages: "ci: orbit"},
			severity: ShouldFix, want: []string{"extend the repo's own setup for the code the ticket adds"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := toolingFindings([]toolingChange{tt.change}, "* it works", []string{"lint", "test"}, renamed("TestOld", "TestNew"))
			if len(got) != 1 || got[0].Severity != tt.severity {
				t.Fatalf("findings = %+v, want one %s", got, tt.severity)
			}
			for _, w := range tt.want {
				if !strings.Contains(got[0].Summary, w) {
					t.Errorf("summary %q lacks %q", got[0].Summary, w)
				}
			}
		})
	}
}

// The names a ticket's code removes and adds come from its non-tooling
// changes: a directory is gone only when no file is left in it.
func TestCodeNamesFrom(t *testing.T) {
	diff := `diff --git a/store/store_test.go b/store/store_test.go
--- a/store/store_test.go
+++ b/store/store_test.go
@@ -3 +3 @@
-func TestOld(t *testing.T) {
+func TestNew(t *testing.T) {
diff --git a/internal/old/a.go b/internal/old/a.go
deleted file mode 100644
--- a/internal/old/a.go
+++ /dev/null
@@ -1 +0,0 @@
-package old
diff --git a/internal/new/a.go b/internal/new/a.go
new file mode 100644
--- /dev/null
+++ b/internal/new/a.go
@@ -0,0 +1 @@
+package new
diff --git a/internal/kept/b.go b/internal/kept/b.go
deleted file mode 100644
--- a/internal/kept/b.go
+++ /dev/null
@@ -1 +0,0 @@
-package kept
diff --git a/.github/workflows/ci.yaml b/.github/workflows/ci.yaml
--- a/.github/workflows/ci.yaml
+++ b/.github/workflows/ci.yaml
@@ -1 +1 @@
-      - run: grep TestCIOnly
+      - run: grep TestCINew
`
	n := codeNamesFrom(diff, []string{"internal/kept/c.go", "internal/new/a.go", "store/store_test.go"})
	for _, w := range []string{"TestOld", "internal/old/a.go", "internal/old", "old"} {
		if !n.gone[w] {
			t.Errorf("gone lacks %q: %v", w, n.gone)
		}
	}
	for _, w := range []string{"TestNew", "internal/new/a.go", "internal/new", "new"} {
		if !n.added[w] {
			t.Errorf("added lacks %q: %v", w, n.added)
		}
	}
	for _, w := range []string{"t", "testing.T", "func", "internal/kept", "TestCIOnly"} {
		if n.gone[w] {
			t.Errorf("gone has %q, which the code keeps or only tooling removes", w)
		}
	}
	if n.added["TestCINew"] {
		t.Error("added has TestCINew, which only tooling adds")
	}
}

func TestMakeTargets(t *testing.T) {
	got := makeTargets([]Check{{Name: "lint", Command: "make lint"}, {Name: "test", Command: "make -C svc test COVER=1"},
		{Name: "go", Command: "go test ./..."}})
	if strings.Join(got, ",") != "lint,test" {
		t.Errorf("makeTargets = %q, want lint and test", got)
	}
}

func commitFile(t *testing.T, dir, name, body, msg string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", name)
	gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", msg)
}

// A branch that adds a make lint target for afm's checks is held by the
// gate even though the reviewer found nothing.
func TestGateFlagsAToolingChangeNotInTheCriteria(t *testing.T) {
	i := in(t)
	i.Base = "main"
	gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
	commitFile(t, i.Dir, "Makefile", "lint:\n\ttrue\n", "build: add a make lint target to the Makefile")
	agents := &fakeAgents{t: t, reviews: []string{clean, clean, clean}}
	out, err := gate(t, agents, []Check{{Name: "lint", Command: "make lint"}}).Run(context.Background(), i)
	if err != nil {
		t.Fatal(err)
	}
	if out.Passed {
		t.Fatalf("outcome passed: %+v; want the Makefile change held", out)
	}
	open := openFindings(out.Findings)
	if len(open) != 1 || open[0].File != "Makefile" || !strings.Contains(open[0].Summary, "afm's checks") {
		t.Errorf("open findings = %+v, want one on the Makefile for afm's checks", open)
	}
}

// A new module's Makefile target and CI step, added the way the repo does
// for each module with the reason in the commit, pass review, and the
// outcome says which rule decided.
func TestGatePassesANewModulesTargetAndCIStep(t *testing.T) {
	i := in(t)
	i.Base, i.Criteria = "main", "* ORBIT's API docs are generated and chargeback is tested"
	commitFile(t, i.Dir, "Makefile", "swagger: swagger-platform\n\nswagger-platform:\n\tswag init -d platform\n", "base Makefile")
	commitFile(t, i.Dir, ".github/workflows/ci.yaml", "jobs:\n  test:\n    steps:\n      - run: go test ./platform/...\n", "base CI")
	gitIn(t, i.Dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
	commitFile(t, i.Dir, "Makefile",
		"swagger: swagger-platform swagger-orbit\n\nswagger-platform:\n\tswag init -d platform\n\nswagger-orbit:\n\tswag init -d orbit\n",
		"build(orbit): add a swagger-orbit Makefile target, as platform has")
	commitFile(t, i.Dir, ".github/workflows/ci.yaml",
		"jobs:\n  test:\n    steps:\n      - run: go test ./platform/...\n      - run: go test ./chargeback/...\n",
		"ci(chargeback): run the chargeback tests in CI as for each module")
	out, err := gate(t, &fakeAgents{t: t, reviews: []string{clean}}, passing()).Run(context.Background(), i)
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want it to pass", out, err)
	}
	notes := out.ToolingNotes()
	if len(notes) != 2 || notes[0].File != ".github/workflows/ci.yaml" || notes[1].File != "Makefile" {
		t.Errorf("tooling notes = %+v, want one each for CI and the Makefile", notes)
	}
}

// A branch that replaces a test and re-pins CI's grep from it to its
// replacement passes the gate; one that deletes the grep is held.
func TestGateJudgesACIRepin(t *testing.T) {
	ci := func(test string) string {
		return "jobs:\n  test:\n    steps:\n      # " + test + " guards the rule. A deliberate rename means re-pinning this grep in the same PR.\n" +
			grepFor(test) + "\n      - run: go test ./...\n"
	}
	tests := []struct {
		name, ci string
		passed   bool
	}{
		{name: "re-pinned", ci: ci("TestNew"), passed: true},
		{name: "deleted", ci: "jobs:\n  test:\n    steps:\n      - run: go test ./...\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			i := in(t)
			i.Base = "main"
			commitFile(t, i.Dir, "store/store_test.go", "package store\n\nfunc TestOld(t *testing.T) {}\n", "base test")
			commitFile(t, i.Dir, ".github/workflows/ci.yaml", ci("TestOld"), "base CI")
			gitIn(t, i.Dir, "update-ref", "refs/remotes/origin/main", "HEAD")
			gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
			commitFile(t, i.Dir, "store/store_test.go", "package store\n\nfunc TestNew(t *testing.T) {}\n", "feat(store): replace the rule's test")
			commitFile(t, i.Dir, ".github/workflows/ci.yaml", tt.ci, "ci(store): keep CI's grep in step with TestNew")
			out, err := gate(t, &fakeAgents{t: t, reviews: []string{clean, clean, clean}}, passing()).Run(context.Background(), i)
			if err != nil {
				t.Fatal(err)
			}
			if out.Passed != tt.passed {
				t.Fatalf("passed = %v, want %v: %+v", out.Passed, tt.passed, out.Findings)
			}
			if notes := out.ToolingNotes(); tt.passed && (len(notes) != 1 || !strings.Contains(notes[0].Summary, "in step")) {
				t.Errorf("tooling notes = %+v, want one saying CI was kept in step", notes)
			}
		})
	}
}

// The same change passes when the criteria ask for it.
func TestGatePassesAToolingChangeTheCriteriaAskFor(t *testing.T) {
	i := in(t)
	i.Base, i.Criteria = "main", "* add a lint target to the Makefile"
	gitIn(t, i.Dir, "checkout", "-q", "-b", "ticket")
	commitFile(t, i.Dir, "Makefile", "lint:\n\ttrue\n", "add lint")
	out, err := gate(t, &fakeAgents{t: t, reviews: []string{clean}}, []Check{{Name: "lint", Command: "make lint"}}).Run(context.Background(), i)
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want it to pass", out, err)
	}
}

// The reviewer's brief explains which tooling changes are allowed, with
// examples, and that the narrower rule decides a conflict.
func TestReviewerBriefExplainsToolingChanges(t *testing.T) {
	for _, want := range []string{"new module", "make lint", "loosening", "narrower rule decides", "say which rule decided",
		"quote the changed lines", "not needed by the ticket's code"} {
		if !strings.Contains(reviewerBrief, want) {
			t.Errorf("reviewer brief lacks %q", want)
		}
	}
}

// Builders, QA and the reviewer get the same tooling rule: keeping the
// repo's own CI in step with the ticket's code is allowed, changes for
// afm's checks are not.
func TestToolingRuleIsGivenToQAAndTheReviewer(t *testing.T) {
	for _, want := range []string{"in step with the ticket's code", "re-pinning", "renames or removes", "their comments",
		"make afm's checks run or pass", "skipping, loosening or removing a check", "setup only afm uses"} {
		if !strings.Contains(ToolingRule, want) {
			t.Errorf("tooling rule lacks %q", want)
		}
	}
	for name, brief := range map[string]string{"reviewer": reviewerBrief, "QA": qaBrief} {
		if !strings.Contains(brief, ToolingRule) {
			t.Errorf("%s brief lacks the tooling rule", name)
		}
	}
}
