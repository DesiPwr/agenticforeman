package sandbox

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// openedPR is DEV-1, whose branch changed README.md and whose pull request
// is open, so its branch is on origin and its worktree has been torn down.
func openedPR(ctx context.Context, t *testing.T, m *Manager) Sandbox {
	t.Helper()
	sb, err := m.Create(ctx, "DEV-1", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	writeFile(t, sb.Dir, "README.md", "built by DEV-1\n")
	git(t, sb.Dir, "commit", "-q", "-am", "work on DEV-1")
	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
	if err := m.Ready(ctx, sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	return sb
}

// moveBase lands a commit on origin's main from the operator's clone.
func (f fixture) moveBase(t *testing.T, name, body string) string {
	t.Helper()
	writeFile(t, f.operator, name, body)
	git(t, f.operator, "add", name)
	git(t, f.operator, "commit", "-q", "-m", "base moves: "+name)
	git(t, f.operator, "push", "-q", "origin", "main")
	return git(t, f.operator, "rev-parse", "HEAD")
}

// pushToPR lands a commit on the pull request's branch on origin from a
// clone of its own, as a person pushing to the pull request would.
func (f fixture) pushToPR(t *testing.T, branch, name, body string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "person")
	git(t, f.operator, "clone", "-q", "-b", branch, f.origin, clone)
	setIdentity(t, clone)
	writeFile(t, clone, name, body)
	git(t, clone, "add", name)
	git(t, clone, "commit", "-q", "-m", "pushed to the PR: "+name)
	git(t, clone, "push", "-q", "origin", branch)
	return git(t, clone, "rev-parse", "HEAD")
}

// reopened fetches the moved base and brings DEV-1's worktree back, as a
// base update does.
func reopened(ctx context.Context, t *testing.T, m *Manager) Sandbox {
	t.Helper()
	if _, err := m.BaseHead(ctx); err != nil {
		t.Fatalf("BaseHead: %v", err)
	}
	sb, err := m.Create(ctx, "DEV-1", "")
	if err != nil {
		t.Fatalf("Create again: %v", err)
	}
	return sb
}

func TestBaseHeadFetchesTheRemoteBase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	want := f.moveBase(t, "other.txt", "x\n")
	got, err := m.BaseHead(ctx)
	if err != nil {
		t.Fatalf("BaseHead: %v", err)
	}
	if got != want {
		t.Errorf("BaseHead = %s, want origin's main %s", got, want)
	}
}

func TestConflictsAgainstAMovedBase(t *testing.T) {
	tests := []struct {
		name       string
		file, body string // what lands on the base
		pushed     string // a file a person pushed to the pull request, if any
		want       []string
	}{
		{name: "same lines changed", file: "README.md", body: "the base's own edit\n", want: []string{"README.md"}},
		{name: "another file", file: "other.txt", body: "x\n", want: nil},
		// afm's copy of the branch never touched other.txt; the pull
		// request on the remote did.
		{name: "a push to the pull request", file: "other.txt", body: "x\n", pushed: "other.txt", want: []string{"other.txt"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			m := f.manager(t)
			sb := openedPR(ctx, t, m)
			if tt.pushed != "" {
				f.pushToPR(t, sb.Branch, tt.pushed, "the person's edit\n")
			}
			f.moveBase(t, tt.file, tt.body)
			if _, err := m.BaseHead(ctx); err != nil {
				t.Fatalf("BaseHead: %v", err)
			}
			got, err := m.Conflicts(ctx, sb)
			if err != nil {
				t.Fatalf("Conflicts: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Conflicts = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMergeBaseMakesAMergeCommitWhenClean(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := openedPR(ctx, t, m)
	before := git(t, f.operator, "rev-parse", sb.Branch)
	base := f.moveBase(t, "other.txt", "x\n")
	sb = reopened(ctx, t, m)
	merge, err := m.MergeBase(ctx, sb)
	if err != nil || merge.Conflicts != nil {
		t.Fatalf("MergeBase = %+v, %v; want a clean merge", merge, err)
	}
	if merge.Tip != before {
		t.Errorf("MergeBase tip = %s, want the branch as it was, %s", merge.Tip, before)
	}
	// A merge commit on top of the branch as it was: its history is kept,
	// never rewritten.
	parents := strings.Fields(git(t, sb.Dir, "log", "-1", "--format=%P"))
	if want := []string{before, base}; !reflect.DeepEqual(parents, want) {
		t.Errorf("HEAD parents = %v, want the branch then the base %v", parents, want)
	}
	if left, err := m.Unresolved(ctx, sb, merge.Tip); err != nil || left != nil {
		t.Errorf("Unresolved = %v, %v; want nothing", left, err)
	}
}

func TestMergeBaseLeavesConflictsToResolve(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	openedPR(ctx, t, m)
	f.moveBase(t, "README.md", "the base's own edit\n")
	sb := reopened(ctx, t, m)
	merge, err := m.MergeBase(ctx, sb)
	if err != nil {
		t.Fatalf("MergeBase: %v", err)
	}
	if want := []string{"README.md"}; !reflect.DeepEqual(merge.Conflicts, want) {
		t.Fatalf("MergeBase conflicts = %v, want %v", merge.Conflicts, want)
	}
	left, err := m.Unresolved(ctx, sb, merge.Tip)
	if err != nil || !reflect.DeepEqual(left, []string{"README.md"}) {
		t.Fatalf("Unresolved before resolving = %v, %v; want README.md", left, err)
	}

	// Resolved but not committed: the base is still not in the branch.
	writeFile(t, sb.Dir, "README.md", "both\n")
	git(t, sb.Dir, "add", "README.md")
	if _, err := m.Unresolved(ctx, sb, merge.Tip); !errors.Is(err, ErrBaseNotMerged) {
		t.Fatalf("Unresolved with the merge uncommitted = %v, want ErrBaseNotMerged", err)
	}
	git(t, sb.Dir, "commit", "-q", "--no-edit")
	if left, err := m.Unresolved(ctx, sb, merge.Tip); err != nil || left != nil {
		t.Errorf("Unresolved after the builder committed = %v, %v; want nothing", left, err)
	}
}

func TestMergeBaseRefusesWhenThePRBranchMoved(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	openedPR(ctx, t, m)
	sb := reopened(ctx, t, m)
	local := git(t, sb.Dir, "rev-parse", "HEAD")
	pushed := f.pushToPR(t, sb.Branch, "other.txt", "the person's edit\n")
	_, err := m.MergeBase(ctx, sb)
	if !errors.Is(err, ErrBranchMoved) {
		t.Fatalf("MergeBase = %v, want ErrBranchMoved", err)
	}
	for _, want := range []string{pushed, local} {
		if !strings.Contains(err.Error(), want[:12]) {
			t.Errorf("MergeBase error %q does not name commit %s", err, want[:12])
		}
	}
	if head := git(t, sb.Dir, "rev-parse", "HEAD"); head != local {
		t.Errorf("worktree moved to %s, want it left at %s", head, local)
	}
}

func TestUnresolvedRefusesARebase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	openedPR(ctx, t, m)
	f.moveBase(t, "README.md", "the base's own edit\n")
	sb := reopened(ctx, t, m)
	merge, err := m.MergeBase(ctx, sb)
	if err != nil {
		t.Fatalf("MergeBase: %v", err)
	}
	// The builder drops the merge and replays its work on the base instead:
	// the base is in the branch, the old tip is not.
	git(t, sb.Dir, "merge", "--abort")
	git(t, sb.Dir, "reset", "-q", "--hard", "origin/main")
	writeFile(t, sb.Dir, "README.md", "both\n")
	git(t, sb.Dir, "commit", "-q", "-am", "work on DEV-1, rebased")
	if _, err := m.Unresolved(ctx, sb, merge.Tip); !errors.Is(err, ErrRebased) {
		t.Fatalf("Unresolved after a rebase = %v, want ErrRebased", err)
	}
}

// mergedOnce is DEV-1's worktree after afm's first, clean merge of a moved
// base, not yet pushed.
func mergedOnce(ctx context.Context, t *testing.T, f fixture, m *Manager) (Sandbox, Merge) {
	t.Helper()
	openedPR(ctx, t, m)
	f.moveBase(t, "other.txt", "x\n")
	sb := reopened(ctx, t, m)
	first, err := m.MergeBase(ctx, sb)
	if err != nil || !reflect.DeepEqual(first.Files, []string{"other.txt"}) {
		t.Fatalf("MergeBase = %+v, %v; want a clean merge of other.txt", first, err)
	}
	return sb, first
}

func TestMergeBaseAgainFollowsABaseThatMovedBeforeThePush(t *testing.T) {
	tests := []struct {
		name       string
		file, body string // what lands on the base after the first merge
		files      []string
		conflicts  []string
	}{
		{name: "clean, listing what it changed", file: "docs.md", body: "y\n", files: []string{"docs.md"}},
		{name: "conflicting, for the builder", file: "README.md", body: "the base's own edit\n", conflicts: []string{"README.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			m := f.manager(t)
			sb, first := mergedOnce(ctx, t, f, m)
			base := f.moveBase(t, tt.file, tt.body)
			again := movedThenMergedAgain(ctx, t, m, sb, first.Tip)
			want := Merge{Tip: first.Tip, Base: base, Conflicts: tt.conflicts, Files: tt.files}
			if !reflect.DeepEqual(again, want) {
				t.Errorf("MergeBaseAgain = %+v, want %+v", again, want)
			}
			if tt.conflicts != nil {
				return
			}
			if left, err := m.Unresolved(ctx, sb, first.Tip); err != nil || left != nil {
				t.Errorf("Unresolved = %v, %v; want nothing after merging again", left, err)
			}
		})
	}
}

// movedThenMergedAgain fetches a base that moved past afm's unpushed merge,
// checks it is seen as not merged, and merges it again.
func movedThenMergedAgain(ctx context.Context, t *testing.T, m *Manager, sb Sandbox, tip string) Merge {
	t.Helper()
	if _, err := m.BaseHead(ctx); err != nil {
		t.Fatalf("BaseHead: %v", err)
	}
	if _, err := m.Unresolved(ctx, sb, tip); !errors.Is(err, ErrBaseNotMerged) {
		t.Fatalf("Unresolved = %v, want the moved base not merged", err)
	}
	again, err := m.MergeBaseAgain(ctx, sb, tip)
	if err != nil {
		t.Fatalf("MergeBaseAgain: %v", err)
	}
	return again
}

func TestMergeBaseAgainOnAnUpToDateBranchChangesNothing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb, first := mergedOnce(ctx, t, f, m)
	head := git(t, sb.Dir, "rev-parse", "HEAD")
	again, err := m.MergeBaseAgain(ctx, sb, first.Tip)
	if err != nil || again.Files != nil || again.Conflicts != nil {
		t.Errorf("MergeBaseAgain = %+v, %v; want nothing changed", again, err)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s, want no new commit", got)
	}
}

func TestMergeBaseAgainRefuses(t *testing.T) {
	tests := []struct {
		name  string
		spoil func(t *testing.T, f fixture, sb Sandbox)
		want  error
	}{
		{name: "a push to the pull request", want: ErrBranchMoved,
			spoil: func(t *testing.T, f fixture, sb Sandbox) { f.pushToPR(t, sb.Branch, "p.txt", "p\n") }},
		{name: "a rewritten history", want: ErrRebased,
			spoil: func(t *testing.T, _ fixture, sb Sandbox) { git(t, sb.Dir, "reset", "-q", "--hard", "origin/main") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			m := f.manager(t)
			sb, first := mergedOnce(ctx, t, f, m)
			f.moveBase(t, "docs.md", "y\n")
			tt.spoil(t, f, sb)
			if _, err := m.BaseHead(ctx); err != nil {
				t.Fatalf("BaseHead: %v", err)
			}
			if _, err := m.MergeBaseAgain(ctx, sb, first.Tip); !errors.Is(err, tt.want) {
				t.Errorf("MergeBaseAgain = %v, want %v", err, tt.want)
			}
		})
	}
}
