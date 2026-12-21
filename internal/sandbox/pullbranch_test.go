package sandbox

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// mergeBaseOnPR merges origin's main into the pull request's branch on
// origin, as GitHub's update-branch does when afm asks it to, and returns
// the merge commit.
func (f fixture) mergeBaseOnPR(t *testing.T, branch string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "github")
	git(t, f.operator, "clone", "-q", "-b", branch, f.origin, clone)
	setIdentity(t, clone)
	git(t, clone, "merge", "-q", "--no-ff", "--no-edit", "-m", "Merge branch 'main' into "+branch, "origin/main")
	git(t, clone, "push", "-q", "origin", branch)
	return git(t, clone, "rev-parse", "HEAD")
}

// pushedWork is DEV-1 with its branch pushed for an open pull request and
// its worktree kept, as a held ticket's is.
func pushedWork(ctx context.Context, t *testing.T, m *Manager) Sandbox {
	t.Helper()
	sb := heldWork(ctx, t, m, "page.txt")
	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
	return sb
}

// TestPullBranchLetsAResumedBuilderPush is a stall seen in practice: GitHub merged
// the base into the open pull request's branch, the builder resumed with a
// commit of its own, and its plain push was refused. After PullBranch the
// push goes through with no fetch by the builder.
func TestPullBranchLetsAResumedBuilderPush(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := pushedWork(ctx, t, m)
	f.moveBase(t, "api.txt", "the producer's api\n")
	remote := f.mergeBaseOnPR(t, sb.Branch)
	// The resumed builder's own commit, made before it pushes.
	writeFile(t, sb.Dir, "page.txt", "more work\n")
	git(t, sb.Dir, "commit", "-q", "-am", "more work on DEV-1")
	local := git(t, sb.Dir, "rev-parse", "HEAD")

	merge, err := m.PullBranch(ctx, sb)
	if err != nil || merge.Conflicts != nil {
		t.Fatalf("PullBranch = %+v, %v; want a clean merge", merge, err)
	}
	if merge.Tip != local || merge.Base != remote {
		t.Errorf("PullBranch = %+v, want tip %s and remote %s", merge, local, remote)
	}
	if !reflect.DeepEqual(merge.Commits, []string{"Merge branch 'main' into " + sb.Branch, "base moves: api.txt"}) {
		t.Errorf("PullBranch commits = %v, want the pull request's merge of the base", merge.Commits)
	}
	parents := strings.Fields(git(t, sb.Dir, "log", "-1", "--format=%P"))
	if want := []string{local, remote}; !reflect.DeepEqual(parents, want) {
		t.Errorf("HEAD parents = %v, want the local branch then the remote's %v", parents, want)
	}
	if left, err := m.Resolved(ctx, sb, merge); left != nil || err != nil {
		t.Errorf("Resolved = %v, %v; want the merge committed", left, err)
	}
	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
}

func TestPullBranchFastForwards(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := pushedWork(ctx, t, m)
	f.moveBase(t, "api.txt", "the producer's api\n")
	remote := f.mergeBaseOnPR(t, sb.Branch)

	merge, err := m.PullBranch(ctx, sb)
	if err != nil || merge.Conflicts != nil {
		t.Fatalf("PullBranch = %+v, %v; want a clean fast-forward", merge, err)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != remote {
		t.Errorf("HEAD = %s, want fast-forwarded to %s", got, remote)
	}
	if !reflect.DeepEqual(merge.Files, []string{"api.txt"}) {
		t.Errorf("PullBranch files = %v, want api.txt", merge.Files)
	}
}

func TestPullBranchLeavesABranchWithTheRemoteAlone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := pushedWork(ctx, t, m)
	writeFile(t, sb.Dir, "page.txt", "more work\n")
	git(t, sb.Dir, "commit", "-q", "-am", "more work on DEV-1")
	before := git(t, sb.Dir, "rev-parse", "HEAD")

	merge, err := m.PullBranch(ctx, sb)
	if err != nil || !reflect.DeepEqual(merge, Merge{}) {
		t.Fatalf("PullBranch = %+v, %v; want nothing merged", merge, err)
	}
	if after := git(t, sb.Dir, "rev-parse", "HEAD"); after != before {
		t.Errorf("HEAD moved from %s to %s", before, after)
	}
}

func TestPullBranchLeavesAnUnpushedBranchAlone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := heldWork(ctx, t, m, "page.txt")
	before := git(t, sb.Dir, "rev-parse", "HEAD")

	merge, err := m.PullBranch(ctx, sb)
	if err != nil || !reflect.DeepEqual(merge, Merge{}) {
		t.Fatalf("PullBranch = %+v, %v; want nothing merged", merge, err)
	}
	if after := git(t, sb.Dir, "rev-parse", "HEAD"); after != before {
		t.Errorf("HEAD moved from %s to %s", before, after)
	}
}

func TestPullBranchLeavesConflictsToResolve(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb := pushedWork(ctx, t, m)
	f.pushToPR(t, sb.Branch, "page.txt", "a person's edit\n")
	writeFile(t, sb.Dir, "page.txt", "the builder's edit\n")
	git(t, sb.Dir, "commit", "-q", "-am", "more work on DEV-1")

	merge, err := m.PullBranch(ctx, sb)
	if err != nil {
		t.Fatalf("PullBranch: %v", err)
	}
	if !reflect.DeepEqual(merge.Conflicts, []string{"page.txt"}) {
		t.Errorf("PullBranch conflicts = %v, want page.txt", merge.Conflicts)
	}
	if left, err := m.Resolved(ctx, sb, merge); !reflect.DeepEqual(left, []string{"page.txt"}) || err != nil {
		t.Errorf("Resolved = %v, %v; want page.txt still in conflict", left, err)
	}
	writeFile(t, sb.Dir, "page.txt", "both\n")
	git(t, sb.Dir, "commit", "-q", "-am", "resolve")
	if left, err := m.Resolved(ctx, sb, merge); left != nil || err != nil {
		t.Errorf("Resolved = %v, %v; want the merge committed", left, err)
	}
	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
}
