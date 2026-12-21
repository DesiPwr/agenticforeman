package scheduler

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const sharedFile = "web/user-management.tsx"

// A ticket started building from staging,
// and while it built another ticket merged into staging changing the same file.
// The gate's checks failed only because the branch no longer merged into
// staging, and afm counted that as fix rounds and stalled the ticket. Now
// the gate's base merge brings the branch up to date first, its builder
// resolves the conflict as a base-merge task, and the ticket goes on.
// The worktree, the branch and the base are real git.
func TestABaseThatMovedWhileTheTicketBuiltIsMergedBeforeTheGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newRepo(t)
	g.commit(t, g.operator, sharedFile, "users\n", "feat(web): user management")
	runGit(t, g.operator, "push", "-q", "origin", "main")
	m := g.manager(t)

	r := newRig(t, "DEV-1")
	r.gate.mergesBase = true
	var dir string
	r.builder.onStart = func(string) {
		r.builder.mu.Lock()
		dir = r.builder.starts[0].Dir
		r.builder.mu.Unlock()
		g.commit(t, dir, sharedFile, "users with roles\n", "feat(web): roles on users (DEV-1)")
		// Another ticket merges while DEV-1 builds, changing the same lines.
		g.commit(t, g.operator, sharedFile, "users with invites\n", "feat(web): invites (DEV-2)")
		runGit(t, g.operator, "push", "-q", "origin", "main")
	}
	r.builder.onResume = func(string) {
		if err := os.WriteFile(dir+"/"+sharedFile, []byte("users with roles and invites\n"), 0o600); err != nil {
			t.Error(err)
		}
		runGit(t, dir, "add", sharedFile)
		runGit(t, dir, "commit", "-q", "--no-edit")
	}
	var merged []bool
	r.gate.judge = func(in review.Input, _ int) review.Outcome {
		merged = append(merged, mergesInto(t, in.Dir, "origin/main"))
		return review.Outcome{Passed: true}
	}
	s := r.scheduler(t, 1)
	s.d.Sandboxes, s.d.Bases = m, m
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Fatalf("DEV-1 = %s, want done", tk.State)
	}
	if len(merged) == 0 || !merged[0] {
		t.Errorf("the gate judged a branch without the base's newest commit (per review: %v)", merged)
	}
	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "conflicts in: "+sharedFile) || !strings.Contains(prompts[0], "never rebase") {
		t.Errorf("resume prompts = %q, want one base-merge task resolving %s", prompts, sharedFile)
	}
	ms := baseMergesOf(t, r, "DEV-1")
	if len(ms) != 1 || !slices.Equal(ms[0].Conflicts, []string{sharedFile}) || ms[0].Reason != gateMergeReason {
		t.Errorf("base merges = %+v, want one before the gate with its conflict", ms)
	}
}

// mergesInto reports whether base's commit is in dir's HEAD history and
// nothing is left in conflict.
func mergesInto(t *testing.T, dir, base string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "merge-base", "--is-ancestor", base, "HEAD")
	cmd.Dir = dir
	if cmd.Run() != nil {
		return false
	}
	cmd = exec.CommandContext(t.Context(), "git", "diff", "--name-only", "--diff-filter=U")
	cmd.Dir = dir
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == ""
}

// A base update merges and follows the base itself, so the gate's base
// merge leaves it alone, and a branch the base did not move under is not
// merged into.
func TestTheGatesBaseMergeLeavesBaseUpdatesAndUnmovedBases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	b := newBases("b1")
	s.d.Bases = b
	j := &job{s: s, t: tracker.Ticket{Key: "DEV-1"}, sb: sandbox.Sandbox{Key: "DEV-1"}, tip: "t1"}
	b.moveOn("DEV-1", sandbox.Merge{Tip: "t1", Base: "b2"})
	if merged, err := j.mergeForGate(ctx); merged || err != nil {
		t.Errorf("base update: merged = %v, %v, want nothing merged", merged, err)
	}
	j.tip = ""
	if merged, err := j.mergeForGate(ctx); !merged || err != nil {
		t.Errorf("moved base: merged = %v, %v, want it merged", merged, err)
	}
	if merged, err := j.mergeForGate(ctx); merged || err != nil {
		t.Errorf("unmoved base: merged = %v, %v, want nothing merged", merged, err)
	}
}
