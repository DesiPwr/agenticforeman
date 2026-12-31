package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// editor is a builder that writes files in its worktree and, when given a
// subject, commits them under it and reports done.
type editor struct {
	files   []string
	subject string
}

// doneReport is a builder's turn reporting its work done.
var doneReport = agentrt.Result{SessionID: "s1", Report: &agentrt.Report{Status: "done", Summary: "built"}}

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
		return doneReport, nil
	}
	return doneReport, commitAs(ctx, req.Dir, e.subject, e.files...)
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

// A ticket resumed on a worker with its code already built, whose builder
// changes nothing, ends done with the branch's head as pushed, so the run
// goes on to its review or CI.
func TestAWorkerBuildOfEarlierWorkThatChangesNothingEndsDone(t *testing.T) {
	w, g, pushed := connectedWorker(t, "{type}({scope}): {summary} ({KEY})", "feat(orbit): ORBIT LookUp (XY-5049)")
	r := w.run(context.Background(), g)
	if r.Outcome != workerproto.OutcomeDone || r.Head != pushed {
		t.Errorf("run = %+v; want done at the pushed head %s", r, pushed)
	}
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
	w := stubbedBuilder(t, "o/api", bare, editor{})
	g := workerproto.WorkGrant{Lease: "L1", Run: 1, Ticket: workerproto.Ticket{Key: "XY-5049", Title: "ORBIT LookUp"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/xy-5049"}, CommitTemplate: tmpl}
	return w, g, pushed
}

// Commits already pushed on the branch out of the repo's shape are not
// reworded, as that needs a force push afm never does: the worker holds
// the ticket for a person, naming them, before its builder runs.
func TestAWorkerHoldsEarlierWorkWhosePushedCommitsAreOutOfShape(t *testing.T) {
	w, g, pushed := connectedWorker(t, "{type}({scope}): {summary} ({KEY})", "feat: XY-5049 ORBIT LookUp")
	w.cfg.Runtime = editor{files: []string{"orbit/parcel.go"}, subject: "fix(orbit): read the parcel (XY-5049)"}
	r := w.run(context.Background(), g)
	if r.Outcome != workerproto.OutcomeHeld {
		t.Fatalf("run = %+v; want it held for a person", r)
	}
	for _, want := range []string{`"feat: XY-5049 ORBIT LookUp"`, pushed[:12], "force push"} {
		if !strings.Contains(r.Why, want) {
			t.Errorf("why %q does not name %q", r.Why, want)
		}
	}
	if got := gitOutput(t, w.repos[0].Remote, "rev-parse", "afm/xy-5049"); got != pushed {
		t.Errorf("origin's branch = %s; want the pushed head %s, untouched", got, pushed)
	}
}
