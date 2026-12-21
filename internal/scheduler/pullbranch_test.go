package scheduler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DEV-138's pull request is open and its
// ticket held with a commit of its own not yet pushed. afm had GitHub merge
// the base into the pull request's branch meanwhile, so the remote branch
// has a merge commit the local one lacks. A person's decision resumes the
// ticket, and its builder's plain push must go through: builders may not
// fetch or merge, so only afm can bring the remote's commits in.
func TestAResumedBuilderPushesAfterGitHubMergedTheBaseIntoItsPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newRepo(t)
	m := g.manager(t)
	held, err := m.Create(ctx, "DEV-138", "Title DEV-138")
	if err != nil {
		t.Fatal(err)
	}
	g.commit(t, held.Dir, "web/timeline.ts", "page\n", "feat(web): timeline page (DEV-138)")
	runGit(t, held.Dir, "push", "-q", "origin", held.Branch)
	g.commit(t, g.operator, timelineAPI, "package app\n", "feat(api): ticket timeline (DEV-137)")
	runGit(t, g.operator, "push", "-q", "origin", "main")
	g.mergeBaseOnPR(t, held.Branch)
	g.commit(t, held.Dir, "web/steps.ts", "steps\n", "feat(web): timeline steps (DEV-138)")

	r := newRig(t, "DEV-138")
	ct := newCriteriaTracker(r.tracker, map[string]string{"DEV-137": criteria137, "DEV-138": criteria138})
	r.timelineV2(t)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-138", State: StateHeld}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveSession(ctx, store.Session{ID: "sess-DEV-138", RunID: r.runID, TicketKey: "DEV-138", Role: RoleBuilder, Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	d := fileHold(t, r)
	answer(t, r, d.ID)
	var mu sync.Mutex
	var pushes []string
	r.builder.onResume = func(string) {
		// The builder's own turn: a commit, then a plain push, no fetch.
		out := builderPush(t, held.Dir, held.Branch)
		mu.Lock()
		pushes = append(pushes, out)
		mu.Unlock()
	}
	s := r.brokered(t, 1, run44Architect())
	s.d.Tracker, s.d.Decisions, s.d.Sandboxes, s.d.Bases = ct, r.store, m, m
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(pushes) == 0 || pushes[0] != "" {
		t.Fatalf("DEV-138's builder could not push after it resumed: %q", pushes)
	}
	prompts := r.resumes()
	for _, want := range []string{"pull request's branch", "Merge branch 'main' into " + held.Branch} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("first resume prompt lacks %q:\n%s", want, prompts[0])
		}
	}
}

// A pull of the pull request's branch that conflicts gives the conflicts to
// the builder as a catch-up's are, leaves the base's catch-up until they
// are resolved, and checks they were before the build goes on.
func TestAPullsConflictsGoToItsBuilder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		unresolved []string
		wantState  string
	}{
		{"resolved", nil, StateDone},
		{"left in conflict", []string{"a.go"}, StateStalled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkPullConflicts(t, tt.unresolved, tt.wantState) })
	}
}

func checkPullConflicts(t *testing.T, unresolved []string, wantState string) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	heldBefore(t, r, "sess-old")
	b := newBases("b2")
	b.pull["DEV-1"] = sandbox.Merge{Tip: "t1", Base: "r2", Conflicts: []string{"a.go"}, Commits: []string{"Merge branch 'main'"}}
	b.catchUp["DEV-1"] = sandbox.Merge{Tip: "t1", Base: "b2", Files: []string{"b.go"}}
	b.unresolved["DEV-1"] = unresolved
	s := r.scheduler(t, 1)
	s.d.Bases = b
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	prompts := r.resumes()
	if len(prompts) == 0 || !strings.Contains(prompts[0], "pull request's branch") ||
		!strings.Contains(prompts[0], "conflicts in: a.go") || !strings.Contains(prompts[0], "never rebase") {
		t.Errorf("resume prompts = %q, want the pull's conflicts for the builder to resolve", prompts)
	}
	if got := b.caughtUp(); len(got) != 0 {
		t.Errorf("caught up = %v, want the base left until the pull's conflicts are resolved", got)
	}
	if tips := b.unresolvedTips(); !slices.Contains(tips, "t1") {
		t.Errorf("Resolved tips = %v, want the branch's commit from before the pull", tips)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != wantState {
		t.Errorf("DEV-1 = %s, want %s", tk.State, wantState)
	}
}

// mergeBaseOnPR merges origin's main into branch on origin, as GitHub's
// update-branch does when afm asks it to.
func (r repo) mergeBaseOnPR(t *testing.T, branch string) {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "github")
	runGit(t, r.operator, "clone", "-q", "-b", branch, r.origin, clone)
	runGit(t, clone, "config", "user.name", "GitHub")
	runGit(t, clone, "config", "user.email", "noreply@github.com")
	runGit(t, clone, "merge", "-q", "--no-ff", "--no-edit", "-m", "Merge branch 'main' into "+branch, "origin/main")
	runGit(t, clone, "push", "-q", "origin", branch)
}

// builderPush commits in dir and pushes branch, returning git's output if
// the push failed, or "" if it went through.
func builderPush(t *testing.T, dir, branch string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "web", "who.ts"), []byte("who\n"), 0o600); err != nil {
		return err.Error()
	}
	for _, args := range [][]string{{"add", "web/who.ts"}, {"commit", "-q", "-m", "feat(web): who did each step"}, {"push", "-q", "origin", branch}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			return string(out) + err.Error()
		}
	}
	return ""
}
