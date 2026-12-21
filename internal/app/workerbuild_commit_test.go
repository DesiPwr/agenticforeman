package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// editor is a builder that writes files in its worktree and, when given a
// subject, commits the first of them itself, as a builder may though it is
// told not to.
type editor struct {
	files   []string
	subject string
}

func (editor) Name() string                       { return "fake" }
func (editor) Capabilities() []agentrt.Capability { return nil }
func (e editor) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return e.Start(ctx, req)
}

func (e editor) Start(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	for _, f := range e.files {
		p := filepath.Join(req.Dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return agentrt.Result{}, err //nolint:wrapcheck // a test double
		}
		if err := os.WriteFile(p, []byte("package x\n"), 0o600); err != nil {
			return agentrt.Result{}, err //nolint:wrapcheck // a test double
		}
	}
	if e.subject == "" {
		return agentrt.Result{}, nil
	}
	for _, args := range [][]string{{"add", e.files[0]}, {"commit", "-q", "-m", e.subject}} {
		//nolint:gosec // a test double
		if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", req.Dir}, args...)...).CombinedOutput(); err != nil {
			return agentrt.Result{}, &exec.ExitError{Stderr: out}
		}
	}
	return agentrt.Result{}, nil
}

// A connected worker commits its builder's work with a subject in
// the repo's commit shape, its type and scope read from the change as a
// pull request title's are, not "feat: KEY title"; a builder's own commit
// out of the shape is reworded before the push. A repo with no shape keeps
// the subject it had.
func TestAConnectedWorkerCommitsInTheReposShape(t *testing.T) {
	const shape = "{type}({scope}): {summary} ({KEY})"
	for _, c := range []struct {
		name, template string
		b              editor
		want           string // the branch's subjects on the base, newest first
	}{
		{"afm commits the work", shape, editor{files: []string{"orbit/lookup.go"}},
			"feat(orbit): ORBIT LookUp (XY-5049)"},
		{"a builder's commit out of the shape is reworded", shape,
			editor{files: []string{"orbit/lookup.go", "orbit/parcel.go"}, subject: "feat: XY-5049 look up the parcel"},
			"feat(orbit): ORBIT LookUp (XY-5049)"},
		{"a builder's commit in the shape stays", shape,
			editor{files: []string{"orbit/lookup.go", "orbit/parcel.go"}, subject: "fix(orbit): read the parcel (XY-5049)"},
			"fix(orbit): ORBIT LookUp (XY-5049)\nfix(orbit): read the parcel (XY-5049)"},
		{"a repo with no shape", "", editor{files: []string{"orbit/lookup.go"}}, "feat: XY-5049 ORBIT LookUp"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree, head := buildOnConnectedWorker(t, c.b, c.template)
			if got := gitOutput(t, tree, "log", "--format=%s", "origin/main.."+head); got != c.want {
				t.Errorf("commits:\n%s\nwant:\n%s", got, c.want)
			}
			files := gitOutput(t, tree, "ls-tree", "-r", "--name-only", head)
			for _, f := range c.b.files {
				if !strings.Contains(files, f) {
					t.Errorf("the commit holds %q; want the builder's %s", files, f)
				}
			}
		})
	}
}

// buildOnConnectedWorker builds XY-5049 with builder b through a connected
// worker's workerBuilder, its grant carrying commit template tmpl, and
// returns the ticket's worktree and the head the build gave.
func buildOnConnectedWorker(t *testing.T, b editor, tmpl string) (tree, head string) {
	t.Helper()
	ctx := context.Background()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@x", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	bare, seed := filepath.Join(dir, "api.git"), filepath.Join(dir, "seed")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, dir, "clone", "-q", bare, seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	w := &workerBuilder{repos: []link.Repo{{Name: "o/api", Remote: bare}}, warm: filepath.Join(dir, "warm"),
		trees: filepath.Join(dir, "trees"), rt: b, log: discard()}
	g := workerproto.WorkGrant{Lease: "L1", Ticket: workerproto.Ticket{Key: "XY-5049", Title: "ORBIT LookUp"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/xy-5049"}, CommitTemplate: tmpl}
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	head, err = w.build(ctx, tree, g)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return tree, head
}

// gitOutput is git's trimmed output in dir.
func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// A ticket resumed on a worker with its code already built, whose
// builder changes nothing, ends done with the branch's head as pushed, so
// the run goes on to its review or CI.
func TestAWorkerBuildOfEarlierWorkThatChangesNothingEndsDone(t *testing.T) {
	head, pushed, err := buildChangingNothing(t, "feat(orbit): ORBIT LookUp (XY-5049)")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if head != pushed {
		t.Errorf("head = %s; want the branch's pushed head %s", head, pushed)
	}
}

// With no earlier work, a builder that changes nothing still fails
// the build.
func TestAWorkerBuildWithNoEarlierWorkThatChangesNothingFails(t *testing.T) {
	head, _, err := buildChangingNothing(t, "")
	if err == nil || !strings.Contains(err.Error(), "the builder changed nothing") {
		t.Fatalf("build = %q, %v; want it to fail as the builder changed nothing", head, err)
	}
}

// buildChangingNothing builds XY-5049 on a connected worker whose builder
// changes nothing, with earlier as connectedWorker takes it, and gives the
// build's head, the branch's pushed head and the build's error.
func buildChangingNothing(t *testing.T, earlier string) (head, pushed string, err error) {
	t.Helper()
	w, g, pushed := connectedWorker(t, "{type}({scope}): {summary} ({KEY})", earlier)
	ctx := context.Background()
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	head, err = w.build(ctx, tree, g)
	return head, pushed, err
}

// connectedWorker is a connected worker's workerBuilder over a fresh origin
// whose main has one commit, with a builder that changes nothing, and the
// grant of XY-5049 under commit template tmpl. A non-empty earlier is the
// subject of a commit pushed on the ticket's branch before the build, whose
// head is returned; otherwise the branch was never pushed.
func connectedWorker(t *testing.T, tmpl, earlier string) (*workerBuilder, workerproto.WorkGrant, string) {
	t.Helper()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@x", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	bare, seed := filepath.Join(dir, "api.git"), filepath.Join(dir, "seed")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, dir, "clone", "-q", bare, seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	pushed := ""
	if earlier != "" {
		if err := os.WriteFile(filepath.Join(seed, "lookup.go"), []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, seed, "add", "lookup.go")
		gitIn(t, seed, "commit", "-q", "-m", earlier)
		gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/afm/xy-5049")
		pushed = gitOutput(t, seed, "rev-parse", "HEAD")
	}
	w := &workerBuilder{repos: []link.Repo{{Name: "o/api", Remote: bare}}, warm: filepath.Join(dir, "warm"),
		trees: filepath.Join(dir, "trees"), rt: editor{}, log: discard()}
	g := workerproto.WorkGrant{Lease: "L1", Ticket: workerproto.Ticket{Key: "XY-5049", Title: "ORBIT LookUp"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/xy-5049"}, CommitTemplate: tmpl}
	return w, g, pushed
}

// On a branch with earlier work, a builder's own commit out of the
// repo's shape is reworded before the worker reports done, so every commit
// on the branch since the base is in the shape, and the push stays a
// fast-forward of what was pushed.
func TestAWorkerRewordsCommitsOnEarlierWorkBeforeItReportsDone(t *testing.T) {
	const shape = "{type}({scope}): {summary} ({KEY})"
	w, g, pushed := connectedWorker(t, shape, "feat(orbit): ORBIT LookUp (XY-5049)")
	w.rt = editor{files: []string{"orbit/parcel.go"}, subject: "fix: XY-5049 read the parcel"}
	ctx := context.Background()
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	head, err := w.build(ctx, tree, g)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// Every commit since the base is checked, the pushed ones included.
	gitIn(t, tree, "update-ref", "refs/remotes/origin/afm/xy-5049", "origin/main")
	c := commitcheck.New("origin/main", "origin", naming.Shapes{Commit: shape})
	if err := c.Check(ctx, "XY-5049", tree, "afm/xy-5049"); err != nil {
		t.Errorf("commits since the base: %v\n%s", err, gitOutput(t, tree, "log", "--format=%s", "origin/main..HEAD"))
	}
	if got := gitOutput(t, tree, "rev-list", "--count", pushed+".."+head); got != "1" {
		t.Errorf("%s commits on the pushed head; want 1, the builder's work reworded", got)
	}
}

// Commits already pushed on the branch out of the repo's shape are not
// reworded, as that needs a force push afm never does: the worker holds
// the ticket for a person, naming them, before its builder runs.
func TestAWorkerHoldsEarlierWorkWhosePushedCommitsAreOutOfShape(t *testing.T) {
	w, g, pushed := connectedWorker(t, "{type}({scope}): {summary} ({KEY})", "feat: XY-5049 ORBIT LookUp")
	w.rt = editor{files: []string{"orbit/parcel.go"}}
	ctx := context.Background()
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	head, err := w.build(ctx, tree, g)
	if !errors.Is(err, fleet.ErrHeld) {
		t.Fatalf("build = %q, %v; want it held for a person", head, err)
	}
	for _, want := range []string{`"feat: XY-5049 ORBIT LookUp"`, pushed[:12], "force push"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("why %q does not name %q", err, want)
		}
	}
	if got := gitOutput(t, tree, "rev-parse", "HEAD"); got != pushed {
		t.Errorf("HEAD = %s; want the pushed head %s, untouched", got, pushed)
	}
	if _, err := os.Stat(filepath.Join(tree, "orbit/parcel.go")); err == nil {
		t.Error("the builder ran; want the ticket held before it")
	}
}
