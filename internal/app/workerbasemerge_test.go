package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// resolver is a builder that, when resolve is set, resolves a conflict in
// file by writing its own text over it, and keeps the prompt it was given.
type resolver struct {
	file    string
	resolve bool
	commit  bool
	prompt  *string
}

func (resolver) Name() string                       { return "fake" }
func (resolver) Capabilities() []agentrt.Capability { return nil }
func (r resolver) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return r.Start(ctx, req)
}

func (r resolver) Start(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	*r.prompt = req.Prompt
	if !r.resolve {
		return doneReport, nil
	}
	if err := os.WriteFile(filepath.Join(req.Dir, r.file), []byte("resolved\n"), 0o600); err != nil {
		return agentrt.Result{}, err //nolint:wrapcheck // a test double
	}
	if !r.commit {
		return doneReport, nil
	}
	return doneReport, commitAs(ctx, req.Dir, "merge main", r.file)
}

// baseMovedWorker is a connected worker over an origin whose main moved
// under XY-5049's pushed branch, both changing lookup.go, so its pull
// request conflicts; its grant is the base update round on that pull
// request. It returns the worker, the grant, the branch's pushed head and
// the base's head.
func baseMovedWorker(t *testing.T, b resolver) (w *workerBuilder, g workerproto.WorkGrant, pushed, base string) {
	t.Helper()
	w, g, _ = connectedWorker(t, "", "")
	w.cfg.Runtime = b
	bare := w.repos[0].Remote
	seed := filepath.Join(t.TempDir(), "seed")
	gitIn(t, filepath.Dir(seed), "clone", "-q", bare, seed)
	commit := func(text, subject string) string {
		if err := os.WriteFile(filepath.Join(seed, "lookup.go"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, seed, "add", "lookup.go")
		gitIn(t, seed, "commit", "-q", "-m", subject)
		return gitOutput(t, seed, "rev-parse", "HEAD")
	}
	commit("package x\n", "start lookup")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitIn(t, seed, "checkout", "-q", "-b", "afm/xy-5049")
	pushed = commit("package x // the branch\n", "feat(orbit): ORBIT LookUp (XY-5049)")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/afm/xy-5049")
	gitIn(t, seed, "checkout", "-q", "main")
	base = commit("package x // the base\n", "change lookup on main")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	g.Earlier = &workerproto.EarlierWork{Branch: "afm/xy-5049", PR: 7, MergeBase: true}
	return w, g, pushed, base
}

// A worker's round on a pull request whose base moved merges the base into
// the branch before its builder runs, tells the builder which files
// conflict, and pushes the resolved merge as a merge commit, whether afm or
// the builder committed it.
func TestAWorkerRoundForAMovedBaseMergesItAndPushesTheResolvedMerge(t *testing.T) {
	for _, commit := range []bool{false, true} {
		var prompt string
		w, g, pushed, base := baseMovedWorker(t, resolver{file: "lookup.go", resolve: true, commit: commit, prompt: &prompt})
		r := w.run(context.Background(), g)
		if r.Outcome != workerproto.OutcomeDone {
			t.Fatalf("builder commits %v: run = %+v", commit, r)
		}
		for _, want := range []string{"lookup.go", "conflict"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the builder's prompt %q does not name %q", prompt, want)
			}
		}
		bare := w.repos[0].Remote
		if parents := strings.Fields(gitOutput(t, bare, "rev-list", "--parents", "-n1", "afm/xy-5049")); len(parents) != 3 {
			t.Errorf("builder commits %v: parents %v; want a merge commit", commit, parents)
		}
		for _, c := range []string{pushed, base} {
			gitIn(t, bare, "merge-base", "--is-ancestor", c, "afm/xy-5049")
		}
		if got := gitOutput(t, bare, "show", "afm/xy-5049:lookup.go"); got != "resolved" {
			t.Errorf("lookup.go = %q; want the builder's resolution", got)
		}
	}
}

// A builder that leaves the merge's conflict unresolved fails the round,
// naming the file, and nothing with conflict markers is pushed.
func TestAWorkerRoundWhoseBuilderLeavesTheConflictFailsNamingIt(t *testing.T) {
	var prompt string
	w, g, pushed, _ := baseMovedWorker(t, resolver{file: "lookup.go", prompt: &prompt})
	r := w.run(context.Background(), g)
	if r.Outcome != workerproto.OutcomeFailed || !strings.Contains(r.Why, "lookup.go") {
		t.Fatalf("run = %+v; want it to fail naming lookup.go", r)
	}
	if got := gitOutput(t, w.repos[0].Remote, "rev-parse", "afm/xy-5049"); got != pushed {
		t.Errorf("origin's branch = %s; want the pushed head %s", got, pushed)
	}
}
