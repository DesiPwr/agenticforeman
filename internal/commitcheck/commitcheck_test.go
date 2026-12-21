package commitcheck

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes name and commits it with subject.
func commit(t *testing.T, dir, name, subject string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(subject+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", subject)
}

// repo is a real git repo whose main has one commit, checked out on
// branch afm/dev-2.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
	commit(t, dir, "README.md", "base")
	git(t, dir, "checkout", "-q", "-b", "afm/dev-2")
	return dir
}

const conventional = "{type}({scope}): {summary} ({KEY})"

func checker() *Checker {
	return New("main", "origin", naming.Shapes{Commit: conventional})
}

func TestEveryNewSubjectInShapePasses(t *testing.T) {
	dir := repo(t)
	commit(t, dir, "a.go", "feat(api): add a (DEV-2)")
	commit(t, dir, "b.go", "test: cover b (DEV-2)")
	if err := checker().Check(context.Background(), "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
}

func TestACommitOutOfShapeIsRefusedWithItsSubjectAndTheTemplate(t *testing.T) {
	dir := repo(t)
	commit(t, dir, "a.go", "feat(api): add a (DEV-2)")
	commit(t, dir, "b.go", "wip on b")
	err := checker().Check(context.Background(), "DEV-2", dir, "afm/dev-2")
	if !errors.Is(err, ErrSubject) {
		t.Fatalf("Check = %v, want ErrSubject", err)
	}
	for _, want := range []string{`"wip on b"`, conventional, "DEV-2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "add a") {
		t.Errorf("error names a subject in shape: %v", err)
	}
	var r *Refused
	if !errors.As(err, &r) || len(r.Subjects) != 1 || r.Subjects[0] != "wip on b" {
		t.Errorf("refused = %+v", r)
	}
}

func TestNoTemplateTakesAnySubject(t *testing.T) {
	dir := repo(t)
	commit(t, dir, "a.go", "wip")
	if err := New("main", "origin", naming.Shapes{}).Check(context.Background(), "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
}

func TestMergesAndPushedCommitsAreNotChecked(t *testing.T) {
	dir := repo(t)
	commit(t, dir, "a.go", "already pushed, out of shape")
	// The branch as it is on the remote: its commits are no longer new.
	git(t, dir, "update-ref", "refs/remotes/origin/afm/dev-2", "HEAD")
	git(t, dir, "checkout", "-q", "main")
	commit(t, dir, "m.go", "main moved")
	git(t, dir, "checkout", "-q", "afm/dev-2")
	git(t, dir, "merge", "-q", "--no-ff", "-m", "Merge main into afm/dev-2", "main")
	commit(t, dir, "b.go", "fix(api): b (DEV-2)")
	if err := checker().Check(context.Background(), "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
}

func TestAnUnreadableBranchIsRefused(t *testing.T) {
	dir := repo(t)
	err := checker().Check(context.Background(), "DEV-2", dir, "no-such-branch")
	if err == nil || errors.Is(err, ErrSubject) {
		t.Errorf("Check = %v, want a read error", err)
	}
	if err := checker().Check(context.Background(), "DEV-2", dir, "-x"); err == nil {
		t.Error("an option-like branch was read")
	}
}

func TestUndoKeepsTheWorkStagedFromTheOldestRefusedCommit(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	commit(t, dir, "a.go", "feat(api): add a (DEV-2)")
	kept := git(t, dir, "rev-parse", "HEAD")
	commit(t, dir, "b.go", "wip on b")
	commit(t, dir, "c.go", "fix(api): c (DEV-2)")
	before, err := Tree(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	c := checker()
	r := refusal(t, c, dir)
	if err := c.Undo(ctx, dir, "afm/dev-2", r); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != kept {
		t.Errorf("HEAD = %s, want the commit before the refused one %s", got, kept)
	}
	if staged := git(t, dir, "diff", "--cached", "--name-only"); staged != "b.go\nc.go" {
		t.Errorf("staged = %q, want b.go and c.go", staged)
	}
	// Committed again in shape, the tree is the one checked before.
	git(t, dir, "commit", "-q", "-m", "feat(api): b and c (DEV-2)")
	if after, _ := Tree(ctx, dir); after != before {
		t.Errorf("tree = %s, want %s", after, before)
	}
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check after the rewrite = %v", err)
	}
}

func TestUndoRefusesToFlattenAMerge(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	commit(t, dir, "a.go", "wip on a")
	git(t, dir, "checkout", "-q", "main")
	commit(t, dir, "m.go", "main moved")
	git(t, dir, "checkout", "-q", "afm/dev-2")
	git(t, dir, "merge", "-q", "--no-ff", "-m", "Merge main", "main")
	head := git(t, dir, "rev-parse", "HEAD")
	c := checker()
	r := refusal(t, c, dir)
	if err := c.Undo(ctx, dir, "afm/dev-2", r); err == nil || !strings.Contains(err.Error(), "merge") {
		t.Errorf("Undo = %v, want a refusal naming the merge", err)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s", got)
	}
}

func refusal(t *testing.T, c *Checker, dir string) *Refused {
	t.Helper()
	var r *Refused
	if err := c.Check(context.Background(), "DEV-2", dir, "afm/dev-2"); !errors.As(err, &r) {
		t.Fatalf("Check = %v, want a refusal", err)
	}
	return r
}
