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

// repo is a real origin and the operator's clone of it, for tests that need
// a ticket's branch to be a real git branch.
type repo struct{ origin, operator, root string }

func newRepo(t *testing.T) repo {
	t.Helper()
	base := t.TempDir()
	r := repo{origin: filepath.Join(base, "origin.git"), operator: filepath.Join(base, "operator"), root: filepath.Join(base, "worktrees")}
	runGit(t, base, "init", "-q", "--bare", "-b", "main", r.origin)
	runGit(t, base, "clone", "-q", r.origin, r.operator)
	runGit(t, r.operator, "config", "user.name", "Test")
	runGit(t, r.operator, "config", "user.email", "test@example.com")
	r.commit(t, r.operator, "README.md", "hello\n", "initial")
	runGit(t, r.operator, "push", "-q", "origin", "main")
	return r
}

func (r repo) manager(t *testing.T) *sandbox.Manager {
	t.Helper()
	m, err := sandbox.New(sandbox.Config{Repo: r.operator, Root: r.root, Base: "main", Remote: "origin"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// commit writes name in dir and commits it.
func (r repo) commit(t *testing.T, dir, name, body, msg string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "-q", "-m", msg)
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if !filepath.IsAbs(dir) {
		t.Fatalf("refusing to run git in %q: not an absolute path", dir)
	}
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

const timelineAPI = "internal/app/timeline.go"

// DEV-138 was held with its worktree kept
// on a branch cut before DEV-137, the producer of the timeline API, merged.
// The person's decision resumes it, and its builder must find DEV-137's
// timeline API on the branch to extend it, which only a merge of the base
// can bring, since builders may not merge.
func TestADecisionResumesAHeldTicketOnABranchWithTheProducersCode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g := newRepo(t)
	m := g.manager(t)
	held, err := m.Create(ctx, "DEV-138", "Title DEV-138")
	if err != nil {
		t.Fatal(err)
	}
	g.commit(t, held.Dir, "web/timeline.ts", "page\n", "feat(web): timeline page (DEV-138)")
	g.commit(t, g.operator, timelineAPI, "package app\n", "feat(api): ticket timeline (DEV-137)")
	runGit(t, g.operator, "push", "-q", "origin", "main")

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
	var found []bool
	r.builder.onResume = func(string) {
		_, err := os.Stat(filepath.Join(held.Dir, timelineAPI))
		mu.Lock()
		found = append(found, err == nil)
		mu.Unlock()
	}
	s := r.brokered(t, 1, run44Architect())
	s.d.Tracker, s.d.Decisions, s.d.Sandboxes, s.d.Bases = ct, r.store, m, m
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(found) == 0 || !found[0] {
		t.Fatalf("DEV-138's builder resumed without DEV-137's %s on its branch (turns saw it: %v)", timelineAPI, found)
	}
	prompts := r.resumes()
	for _, want := range []string{"base branch moved", "afm merged", timelineAPI, "feat(api): ticket timeline (DEV-137)"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("first resume prompt lacks %q:\n%s", want, prompts[0])
		}
	}
	merges := baseMergesOf(t, r, "DEV-138")
	if len(merges) != 1 || !slices.Contains(merges[0].Files, timelineAPI) || len(merges[0].Conflicts) != 0 {
		t.Errorf("base merges = %+v, want one clean merge bringing in %s", merges, timelineAPI)
	}
}

func baseMergesOf(t *testing.T, r *rig, key string) []BaseMerge {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventBaseMerged)
	if err != nil {
		t.Fatal(err)
	}
	return BaseMerges(evs)
}

// A restart whose merge of the base conflicts gives the conflicts to its
// builder to resolve, and checks they were before the build goes on.
func TestARestartsConflictsGoToItsBuilder(t *testing.T) {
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
		t.Run(tt.name, func(t *testing.T) { checkRestartConflicts(t, tt.unresolved, tt.wantState) })
	}
}

// checkRestartConflicts resumes DEV-1 on a branch whose catch-up merge
// conflicts in a.go, with unresolved left after its builder's turn.
func checkRestartConflicts(t *testing.T, unresolved []string, wantState string) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.sandboxes.kept = true
	heldBefore(t, r, "sess-old")
	b := newBases("b2")
	b.catchUp["DEV-1"] = sandbox.Merge{Tip: "t1", Base: "b2", Conflicts: []string{"a.go"}}
	b.unresolved["DEV-1"] = unresolved
	s := r.scheduler(t, 1)
	s.d.Bases = b
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	prompts := r.resumes()
	if len(prompts) == 0 || !strings.Contains(prompts[0], "conflicts in: a.go") || !strings.Contains(prompts[0], "never rebase") {
		t.Errorf("resume prompts = %q, want the conflicts for the builder to resolve", prompts)
	}
	if tips := b.unresolvedTips(); !slices.Contains(tips, "t1") {
		t.Errorf("Resolved tips = %v, want the branch's commit from before the merge", tips)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != wantState {
		t.Errorf("DEV-1 = %s, want %s", tk.State, wantState)
	}
	if m := baseMergesOf(t, r, "DEV-1"); len(m) != 1 || !slices.Equal(m[0].Conflicts, []string{"a.go"}) {
		t.Errorf("base merges = %+v, want one with its conflicts", m)
	}
}

// A branch that already has the base is not merged into and its builder
// is told nothing about the base.
func TestABranchWithTheBaseBuildsAsBefore(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	b := newBases("b1")
	s.d.Bases = b
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || strings.Contains(r.builder.starts[0].Brief, "base branch moved") {
		t.Errorf("starts = %+v, want one plain build", r.builder.starts)
	}
	if m := baseMergesOf(t, r, "DEV-1"); len(m) != 0 {
		t.Errorf("base merges = %+v, want none", m)
	}
	if got := b.caughtUp(); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("caught up = %v, want DEV-1 checked once", got)
	}
}
