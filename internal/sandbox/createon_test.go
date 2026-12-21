package sandbox

import (
	"context"
	"path/filepath"
	"testing"
)

// A ticket afm takes up again after a stop is built on the branch it
// already had: the local one, kept with its commits.
func TestCreateOnTakesUpTheLocalBranch(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	old, tip := pushedAndRetired(t, m)
	wantTakenUp(t, m, old, tip)
}

// With the local branch gone, it is the one the pull request has on the
// remote, never one recut from the base: pushing that over the remote's
// would be refused.
func TestCreateOnTakesUpTheRemoteBranch(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	old, tip := pushedAndRetired(t, m)
	git(t, f.operator, "branch", "-D", old.Branch)
	wantTakenUp(t, m, old, tip)
}

// GitHub merged the base into the pull request's branch after its worktree
// was torn down (afm asks it to): the worktree made again starts
// at the remote's tip, so the builder's next push is not refused.
func TestCreateTakesUpWhatGitHubMergedIntoTheBranch(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	old, _ := pushedAndRetired(t, m)
	other := filepath.Join(t.TempDir(), "github")
	git(t, filepath.Dir(other), "clone", "-q", f.origin, other)
	setIdentity(t, other)
	git(t, other, "checkout", "-q", old.Branch)
	git(t, other, "commit", "-q", "--allow-empty", "-m", "Merge branch 'main' into "+old.Branch)
	git(t, other, "push", "-q", "origin", old.Branch)
	tip := git(t, other, "rev-parse", "HEAD")

	sb, err := m.Create(context.Background(), "DEV-7", "open pr")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree starts at %s, want the remote branch's tip %s", got, tip)
	}
}

// A local branch with commits the remote lacks is never moved: it is
// afm's own work, kept as it is.
func TestCreateKeepsALocalBranchAheadOfTheRemote(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	old, _ := pushedAndRetired(t, m)
	git(t, f.operator, "branch", "-f", old.Branch, git(t, f.operator, "commit-tree", "-p", old.Branch, "-m", "unpushed", old.Branch+"^{tree}"))
	tip := git(t, f.operator, "rev-parse", old.Branch)

	sb, err := m.Create(context.Background(), "DEV-7", "open pr")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("worktree starts at %s, want the local branch's own tip %s", got, tip)
	}
}

// pushedAndRetired builds DEV-7 on its branch, pushes it as a pull request
// would, and tears its worktree down as an open pull request's is. It
// returns the sandbox it had and its branch's tip.
func pushedAndRetired(t *testing.T, m *Manager) (Sandbox, string) {
	t.Helper()
	ctx := context.Background()
	old, err := m.Create(ctx, "DEV-7", "open pr")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	setIdentity(t, old.Dir)
	writeFile(t, old.Dir, "a.txt", "built\n")
	git(t, old.Dir, "add", "a.txt")
	git(t, old.Dir, "commit", "-q", "-m", "built")
	git(t, old.Dir, "push", "-q", "origin", old.Branch)
	tip := git(t, old.Dir, "rev-parse", "HEAD")
	if err := m.Ready(ctx, old); err != nil {
		t.Fatal(err)
	}
	return old, tip
}

// wantTakenUp checks CreateOn makes DEV-7's worktree again on old's branch
// at tip, and keeps it when asked again.
func wantTakenUp(t *testing.T, m *Manager, old Sandbox, tip string) {
	t.Helper()
	ctx := context.Background()
	sb, err := m.CreateOn(ctx, "DEV-7", old.Branch)
	if err != nil {
		t.Fatalf("CreateOn: %v", err)
	}
	if sb.Branch != old.Branch || sb.Dir != old.Dir {
		t.Errorf("CreateOn = %+v, want a worktree at %s on %s", sb, old.Dir, old.Branch)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("branch starts at %s, want the pull request's tip %s", got, tip)
	}
	if again, err := m.CreateOn(ctx, "DEV-7", old.Branch); err != nil || !again.Kept {
		t.Errorf("CreateOn again = %+v, %v; want the kept worktree", again, err)
	}
}
