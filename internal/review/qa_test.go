package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

func TestQARunsAfterChecksAndBeforeReview(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	i := in(t)
	i.Stack = "Your stack runs as the Docker Compose project afm1-dev-26."
	out, err := gate(t, agents, passing()).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || len(agents.qaStarts) != 1 || len(agents.starts) != 1 {
		t.Fatalf("outcome %+v, %d QA runs, %d reviews; want a pass with one of each", out, len(agents.qaStarts), len(agents.starts))
	}
	q := agents.qaStarts[0]
	// QA checks the branch against the criteria, in the ticket's sandbox,
	// running the repo's own checks.
	for _, want := range []string{input.Criteria, "afm1-dev-26", "echo tests ok", "origin/main"} {
		if !strings.Contains(q.Prompt, want) {
			t.Errorf("QA prompt lacks %q:\n%s", want, q.Prompt)
		}
	}
	// QA runs under its hub name, as the reviewer does, so the pack's
	// test-command hook and stack_test reach it.
	if q.Dir != i.Dir || q.Agent != runtime.QAFor(i.Key) || q.SessionID != "" {
		t.Errorf("QA request = %+v, want a fresh agent in the worktree under its hub name", q)
	}
	// The reviewer has a hub name, so afm's hooks decide its shell.
	if r := agents.starts[0].Agent; r != runtime.ReviewerFor(i.Key) {
		t.Errorf("reviewer agent = %+v, want the ticket's reviewer under its hub name", r)
	}
}

func TestQADoesNotRunWhileChecksFail(t *testing.T) {
	agents := &fakeAgents{t: t}
	checks := []Check{{Name: "test", Command: "exit 1"}}
	if _, err := gate(t, agents, checks).Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.qaStarts) != 0 {
		t.Errorf("QA ran %d times on a branch failing its checks", len(agents.qaStarts))
	}
}

func TestQAFindingsGoBackToTheSameBuilderSession(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaMissed, qaClean}, reviews: []string{clean}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed || out.Rounds != 1 {
		t.Errorf("outcome = %+v, want a pass after one fix round", out)
	}
	// Review waits for QA to pass, so it runs once, after the fix.
	if len(agents.starts) != 1 {
		t.Errorf("reviewer started %d times, want 1", len(agents.starts))
	}
	if len(agents.resumes) != 1 {
		t.Fatalf("builder resumed %d times, want 1", len(agents.resumes))
	}
	r := agents.resumes[0]
	if r.SessionID != "builder-1" || r.Agent != runtime.BuilderFor(input.Key) {
		t.Errorf("fix round went to %q as %+v, want the builder's own session", r.SessionID, r.Agent)
	}
	if !strings.Contains(r.Prompt, "empty list returns 500") || !strings.Contains(r.Prompt, "api.go:9") {
		t.Errorf("builder prompt lacks the QA finding:\n%s", r.Prompt)
	}
	if len(agents.qaStarts) != 2 || !strings.Contains(agents.qaStarts[1].Prompt, "empty list returns 500") {
		t.Errorf("second QA run was not given the previous findings: %+v", agents.qaStarts)
	}
}

func TestStallsAfterTheRoundLimitWithQAFindings(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{qaMissed, qaMissed, qaMissed}}
	out, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed || out.Rounds != 2 || len(agents.resumes) != 2 {
		t.Fatalf("outcome %+v after %d resumes, want a stall after 2 fix rounds", out, len(agents.resumes))
	}
	if len(agents.starts) != 0 {
		t.Error("the reviewer ran although QA never passed")
	}
	if len(out.QAFindings) != 1 || out.QAFindings[0].File != "api.go" {
		t.Errorf("QAFindings = %+v, want the open QA finding", out.QAFindings)
	}
	report := out.Report()
	for _, want := range []string{"stalled", "QA", "empty list returns 500", "api.go:9"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestQAWithoutFindingsBlockIsAnError(t *testing.T) {
	agents := &fakeAgents{t: t, qas: []string{"All good."}}
	_, err := gate(t, agents, passing()).Run(context.Background(), in(t))
	if !errors.Is(err, ErrNoQA) {
		t.Errorf("err = %v, want ErrNoQA", err)
	}
}

func TestQAGetsItsOwnArgs(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{
		Checks: passing(), MaxRounds: 0, CheckTimeout: 10 * time.Second,
		QAArgs: []string{"--permission-mode", "dontAsk", "--allowedTools", "Bash(make test)"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := agents.qaStarts[0].Args; !slices.Contains(got, "Bash(make test)") {
		t.Errorf("QA args = %q", got)
	}
}

// QA is told the one-test command its tools allow, and that it is how a
// criterion's test is seen to fail without the fix and pass with it.
func TestQAIsToldItsTestCommand(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{Checks: passing(), CheckTimeout: 10 * time.Second, TestCommand: "go test -run {test} {package}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	q := agents.qaStarts[0]
	if !strings.Contains(q.Prompt, "`go test -run <test> <package>`") {
		t.Errorf("QA prompt does not name the test command:\n%s", q.Prompt)
	}
	if !strings.Contains(q.Brief, "fails without the fix and passes with it") {
		t.Errorf("QA brief does not say what the test command is for:\n%s", q.Brief)
	}

	agents = &fakeAgents{t: t, reviews: []string{clean}}
	if _, err := gate(t, agents, passing()).Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(agents.qaStarts[0].Prompt, "<test>") {
		t.Errorf("QA prompt names a test command when there is none:\n%s", agents.qaStarts[0].Prompt)
	}
}

// QA reads the ticket's reference repo copies with its file tools, and is
// told where each is; its own args are left as they were.
func TestQAReadsTheTicketsReferenceRepos(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	qaArgs := []string{"--permission-mode", "dontAsk"}
	g, err := New(agents, Config{Checks: passing(), CheckTimeout: 10 * time.Second, QAArgs: qaArgs})
	if err != nil {
		t.Fatal(err)
	}
	i := in(t)
	i.ReadDirs = []string{"/refs/acme/proto/ff0a78ee"}
	i.References = "Reference repos: acme/proto at ff0a78ee: /refs/acme/proto/ff0a78ee"
	if _, err := g.Run(context.Background(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	q := agents.qaStarts[0]
	if j := slices.Index(q.Args, "--add-dir"); j < 0 || q.Args[j+1] != "/refs/acme/proto/ff0a78ee" {
		t.Errorf("QA args = %q, want --add-dir for the copy", q.Args)
	}
	if !strings.Contains(q.Prompt, "acme/proto at ff0a78ee: /refs/acme/proto/ff0a78ee") {
		t.Errorf("QA prompt does not say where the copy is:\n%s", q.Prompt)
	}
	if len(qaArgs) != 2 {
		t.Errorf("the gate's QA args changed: %q", qaArgs)
	}
}

func TestNewRefusesABadTestCommand(t *testing.T) {
	if _, err := New(&fakeAgents{t: t}, Config{Checks: passing(), CheckTimeout: time.Second, TestCommand: "go test {test}"}); err == nil {
		t.Error("New took a test command with no package")
	}
}

func TestChecksRunInTheTicketsSandbox(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	checks := []Check{{Name: "stack", Command: `test "$COMPOSE_PROJECT_NAME" = afm1-dev-26`}}
	i := in(t)
	i.Env = []string{"COMPOSE_PROJECT_NAME=afm1-dev-26"}
	out, err := gate(t, agents, checks).Run(context.Background(), i)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Passed {
		t.Errorf("check did not see the sandbox's Compose project: %+v", out.Failed)
	}
}

func TestQAChecksGetTheTicketsSandbox(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	i := in(t)
	i.Env = []string{"COMPOSE_PROJECT_NAME=afm1-dev-26"}
	if _, err := gate(t, agents, passing()).Run(context.Background(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := agents.qaStarts[0].Env; !slices.Equal(got, i.Env) {
		t.Errorf("QA env = %q, want %q", got, i.Env)
	}
}

func TestQAThatChangesTheWorktreeFailsAndIsUndone(t *testing.T) {
	for name, tt := range map[string]struct {
		edit    func(t *testing.T, dir string)
		changed string
	}{
		"writes a new file": {changed: "notes/qa.txt", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "notes/qa.txt", "scratch")
		}},
		"edits a tracked file": {changed: "main.go", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "main.go", "package broken\n")
		}},
		"commits": {changed: "qa.go", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "qa.go", "package main\n")
			gitIn(t, dir, "add", "qa.go")
			gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "qa")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			i := in(t)
			// The builder left an untracked file; QA's snapshot must keep it.
			writeFile(t, i.Dir, "builder.txt", "keep")
			head := gitIn(t, i.Dir, "rev-parse", "HEAD")
			status := gitIn(t, i.Dir, "status", "--porcelain")
			agents := &fakeAgents{t: t, onQA: func(runtime.Request) { tt.edit(t, i.Dir) }}
			out, err := gate(t, agents, passing()).Run(context.Background(), i)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || len(agents.starts) != 0 || len(agents.resumes) != 0 {
				t.Fatalf("outcome %+v, %d reviews, %d resumes; want QA to fail with no fix round", out, len(agents.starts), len(agents.resumes))
			}
			if len(out.QAFindings) != 1 || !strings.Contains(out.QAFindings[0].Summary, "changed the worktree") {
				t.Fatalf("QAFindings = %+v, want one naming the change", out.QAFindings)
			}
			if report := out.Report(); !strings.Contains(report, tt.changed) {
				t.Errorf("report does not name %s:\n%s", tt.changed, report)
			}
			assertUndone(t, i.Dir, head, status)
		})
	}
}

func TestQAThatEditsAndThenFailsIsStillUndone(t *testing.T) {
	i := in(t)
	head := gitIn(t, i.Dir, "rev-parse", "HEAD")
	status := gitIn(t, i.Dir, "status", "--porcelain")
	crash := errors.New("time cap")
	agents := &fakeAgents{t: t, err: crash}
	ctx, cancel := context.WithCancel(context.Background())
	agents.onQA = func(runtime.Request) {
		writeFile(t, i.Dir, "main.go", "package broken\n")
		writeFile(t, i.Dir, "scratch.txt", "x")
		cancel() // the undo must still run once the run's context is gone
	}
	if _, err := gate(t, agents, passing()).Run(ctx, i); !errors.Is(err, crash) {
		t.Fatalf("err = %v, want the QA crash", err)
	}
	assertUndone(t, i.Dir, head, status)
}

// QA editing a file the builder already left changed keeps its git status, so
// the gate compares contents, and the undo puts back the builder's own
// uncommitted contents rather than the last commit.
func TestQAEditsToTheBuildersUncommittedFilesAreCaughtAndUndone(t *testing.T) {
	for name, tt := range map[string]struct {
		path string
		edit func(t *testing.T, dir string)
	}{
		"a modified tracked file": {path: "main.go", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "main.go", "package qa\n")
		}},
		"an untracked file": {path: "builder.txt", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "builder.txt", "qa was here")
		}},
		"a staged file": {path: "staged.go", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "staged.go", "package qa\n")
			gitIn(t, dir, "add", "staged.go")
		}},
		"a file the builder deleted": {path: "gone.go", edit: func(t *testing.T, dir string) {
			writeFile(t, dir, "gone.go", "package qa\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			i := in(t)
			builderLeavesWork(t, i.Dir)
			want := gitState(t, i.Dir)
			agents := &fakeAgents{t: t, onQA: func(runtime.Request) { tt.edit(t, i.Dir) }}
			out, err := gate(t, agents, passing()).Run(context.Background(), i)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || len(out.QAFindings) != 1 || !strings.Contains(out.QAFindings[0].Summary, tt.path) {
				t.Fatalf("outcome %+v; want QA to fail naming %s", out, tt.path)
			}
			if got := gitState(t, i.Dir); got != want {
				t.Errorf("after the undo:\n%s\nwant:\n%s", got, want)
			}
			assertBuildersWork(t, i.Dir)
		})
	}
}

// builderLeavesWork leaves uncommitted work of every kind: a modified file, an
// untracked one, a staged one and a deleted one.
func builderLeavesWork(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, dir, "gone.go", "package main\n")
	commitAll(t, dir, "gone")
	writeFile(t, dir, "main.go", "package builder\n")
	writeFile(t, dir, "builder.txt", "keep")
	writeFile(t, dir, "staged.go", "package staged\n")
	gitIn(t, dir, "add", "staged.go")
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
}

func assertBuildersWork(t *testing.T, dir string) {
	t.Helper()
	for path, want := range map[string]string{"main.go": "package builder\n", "builder.txt": "keep", "staged.go": "package staged\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want the builder's %q", path, b, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "gone.go")); !os.IsNotExist(err) {
		t.Errorf("gone.go is back (%v); the builder had deleted it", err)
	}
}

// gitState is HEAD, the status and the staged diff, to compare before and after.
func gitState(t *testing.T, dir string) string {
	t.Helper()
	return gitIn(t, dir, "rev-parse", "HEAD") + gitIn(t, dir, "status", "--porcelain") + gitIn(t, dir, "diff", "--cached")
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", msg)
}

// QA checking out another branch is undone by pointing HEAD back at the
// branch it was on; every other branch stays where QA left it, commits and all.
func TestQAThatChecksOutAnotherBranchIsReturnedToItsOwn(t *testing.T) {
	for name, checkout := range map[string][]string{
		"an existing branch": {"checkout", "-q", "other"},
		"a new branch":       {"checkout", "-q", "-b", "qa"},
		"a detached HEAD":    {"checkout", "-q", "--detach", "other"},
	} {
		t.Run(name, func(t *testing.T) {
			i := in(t)
			gitIn(t, i.Dir, "checkout", "-q", "-b", "other")
			writeFile(t, i.Dir, "other.go", "package other\n")
			commitAll(t, i.Dir, "other")
			gitIn(t, i.Dir, "checkout", "-q", "main")
			writeFile(t, i.Dir, "builder.txt", "keep")
			head := gitIn(t, i.Dir, "rev-parse", "HEAD")
			status := gitIn(t, i.Dir, "status", "--porcelain")
			var othersAfterQA string
			agents := &fakeAgents{t: t, onQA: func(runtime.Request) {
				gitIn(t, i.Dir, checkout...)
				writeFile(t, i.Dir, "qa.go", "package qa\n")
				gitIn(t, i.Dir, "add", "qa.go")
				gitIn(t, i.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "qa")
				othersAfterQA = otherBranches(t, i.Dir)
			}}
			out, err := gate(t, agents, passing()).Run(context.Background(), i)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if out.Passed || len(out.QAFindings) != 1 {
				t.Fatalf("outcome %+v; want QA to fail", out)
			}
			if got := gitIn(t, i.Dir, "symbolic-ref", "HEAD"); got != "refs/heads/main\n" {
				t.Errorf("HEAD is on %q, want refs/heads/main", got)
			}
			assertUndone(t, i.Dir, head, status)
			if got := otherBranches(t, i.Dir); got != othersAfterQA {
				t.Errorf("other branches = %q, want them where QA left them: %q", got, othersAfterQA)
			}
		})
	}
}

// otherBranches lists every branch but main, with its commit.
func otherBranches(t *testing.T, dir string) string {
	t.Helper()
	return gitIn(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "--exclude=refs/heads/main", "refs/heads")
}

// assertUndone checks the worktree is back as it was before QA.
func assertUndone(t *testing.T, dir, head, status string) {
	t.Helper()
	if got := gitIn(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	if got := gitIn(t, dir, "status", "--porcelain"); got != status {
		t.Errorf("status after QA = %q, want %q", got, status)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "main.go")); err != nil || string(b) != "package main\n" {
		t.Errorf("main.go = %q, %v; want it as committed", b, err)
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPackCanReplaceTheBriefs(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{
		Checks: passing(), MaxRounds: 0, CheckTimeout: 10 * time.Second,
		QABrief: "Pack QA. End with ```afm-qa", ReviewerBrief: "Pack review.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if agents.qaStarts[0].Brief != "Pack QA. End with ```afm-qa" || agents.starts[0].Brief != "Pack review." {
		t.Errorf("briefs = %q, %q; want the pack's", agents.qaStarts[0].Brief, agents.starts[0].Brief)
	}
}

func TestParseQAFindings(t *testing.T) {
	for name, tt := range map[string]struct {
		text    string
		want    int
		wantErr bool
	}{
		"clean":           {text: qaClean},
		"one finding":     {text: qaMissed, want: 1},
		"a review block":  {text: clean, wantErr: true},
		"unclosed":        {text: "```afm-qa\n{\"findings\": []}", wantErr: true},
		"no findings key": {text: qaBlock(`{}`), wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseQAFindings(tt.text)
			if (err != nil) != tt.wantErr || (err != nil && !errors.Is(err, ErrNoQA)) {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(got) != tt.want {
				t.Errorf("got %d findings, want %d", len(got), tt.want)
			}
		})
	}
}

// QA is told the gate's checks already passed, and how its tools allow them:
// one plain command each. Without that, QA wrapped them in pipes, was refused,
// and stalled a ticket with a must-fix for checks that had passed.
func TestQAKnowsTheChecksPassedAndRunsThemPlain(t *testing.T) {
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	if _, err := gate(t, agents, passing()).Run(context.Background(), in(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(agents.qaStarts) != 1 {
		t.Fatalf("%d QA runs, want 1", len(agents.qaStarts))
	}
	q := agents.qaStarts[0]
	for _, want := range []string{"already passed", "lint", "test"} {
		if !strings.Contains(q.Prompt, want) {
			t.Errorf("QA prompt lacks %q:\n%s", want, q.Prompt)
		}
	}
	for _, want := range []string{"one plain command", "no pipes", "refused", "never a must-fix"} {
		if !strings.Contains(q.Brief, want) {
			t.Errorf("QA brief lacks %q:\n%s", want, q.Brief)
		}
	}
}
