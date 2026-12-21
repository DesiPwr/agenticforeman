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
	prompt  *string
}

func (resolver) Name() string                       { return "fake" }
func (resolver) Capabilities() []agentrt.Capability { return nil }
func (r resolver) Resume(ctx context.Context, req agentrt.Request) (agentrt.Result, error) {
	return r.Start(ctx, req)
}

func (r resolver) Start(_ context.Context, req agentrt.Request) (agentrt.Result, error) {
	*r.prompt = req.Prompt
	if !r.resolve {
		return agentrt.Result{}, nil
	}
	return agentrt.Result{}, os.WriteFile(filepath.Join(req.Dir, r.file), []byte("resolved\n"), 0o600) //nolint:wrapcheck // a test double
}

// baseMovedWorker is a connected worker over an origin whose main moved
// under XY-5049's pushed branch, both changing lookup.go, so its pull
// request conflicts; its grant is the base update round on that pull
// request. It returns the worker, the grant, the branch's pushed head and
// the base's head.
func baseMovedWorker(t *testing.T, b resolver) (w *workerBuilder, g workerproto.WorkGrant, pushed, base string) {
	t.Helper()
	w, g, _ = connectedWorker(t, "", "")
	w.rt = b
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

// A worker's round on a pull request whose base moved merges the
// base into the branch before its builder runs, tells the builder which
// files conflict, and commits the resolved merge as a merge commit that
// pushes as a fast-forward of the branch.
func TestAWorkerRoundForAMovedBaseMergesItAndCommitsTheResolvedMerge(t *testing.T) {
	var prompt string
	w, g, pushed, base := baseMovedWorker(t, resolver{file: "lookup.go", resolve: true, prompt: &prompt})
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
	for _, want := range []string{"lookup.go", "conflict"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the builder's prompt %q does not name %q", prompt, want)
		}
	}
	if parents := strings.Fields(gitOutput(t, tree, "rev-list", "--parents", "-n1", head)); len(parents) != 3 {
		t.Errorf("head %s has parents %v; want a merge commit", head, parents[1:])
	}
	for _, c := range []string{pushed, base} {
		gitIn(t, tree, "merge-base", "--is-ancestor", c, head)
	}
	if got := gitOutput(t, tree, "show", head+":lookup.go"); got != "resolved" {
		t.Errorf("lookup.go = %q; want the builder's resolution", got)
	}
	if err := publishBranch(ctx, tree, g.Plan.Branch); err != nil {
		t.Fatalf("push the merge: %v", err)
	}
	if got := gitOutput(t, tree, "ls-remote", "origin", "refs/heads/afm/xy-5049"); !strings.HasPrefix(got, head) {
		t.Errorf("origin's branch = %q; want the merge %s", got, head)
	}
}

// A builder that leaves the merge's conflict unresolved fails the
// round, naming the file, and nothing with conflict markers is committed.
func TestAWorkerRoundWhoseBuilderLeavesTheConflictFailsNamingIt(t *testing.T) {
	var prompt string
	w, g, pushed, _ := baseMovedWorker(t, resolver{file: "lookup.go", prompt: &prompt})
	ctx := context.Background()
	tree, remove, err := w.prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	head, err := w.build(ctx, tree, g)
	if err == nil || !strings.Contains(err.Error(), "lookup.go") {
		t.Fatalf("build = %q, %v; want it to fail naming lookup.go", head, err)
	}
	if got := gitOutput(t, tree, "rev-parse", "HEAD"); got != pushed {
		t.Errorf("HEAD = %s; want the pushed head %s, nothing committed", got, pushed)
	}
}
