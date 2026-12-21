package checkoutput

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func treeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}} {
		treeGit(t, dir, args...)
	}
	treeWrite(t, dir, "main.go", "package main\n")
	treeGit(t, dir, "add", "-A")
	treeGit(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func treeGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func treeWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTree(t *testing.T, dir string) Tree {
	t.Helper()
	tr, err := ReadTree(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadTree: %v", err)
	}
	return tr
}

// A worktree's state changes with each commit and each change to a file,
// including a second change to a file already changed, and nothing else.
func TestReadTreeSeesEveryChange(t *testing.T) {
	dir := treeRepo(t)
	clean := readTree(t, dir)
	if !clean.Clean() || clean.Head == "" {
		t.Fatalf("fresh tree = %+v, want clean at a commit", clean)
	}
	if again := readTree(t, dir); !again.Same(clean) {
		t.Errorf("unchanged tree read twice differs: %+v, %+v", clean, again)
	}

	treeWrite(t, dir, "main.go", "package main\n\n// one\n")
	edited := readTree(t, dir)
	if edited.Clean() || edited.Same(clean) {
		t.Errorf("edited tree = %+v, want a change", edited)
	}
	treeWrite(t, dir, "main.go", "package main\n\n// two\n")
	if readTree(t, dir).Same(edited) {
		t.Error("a second edit to the same file is not seen")
	}

	treeWrite(t, dir, "new.go", "package main\n")
	if readTree(t, dir).Clean() {
		t.Error("an untracked file is not seen")
	}

	treeGit(t, dir, "add", "-A")
	treeGit(t, dir, "commit", "-q", "-m", "next")
	next := readTree(t, dir)
	if !next.Clean() || next.Head == clean.Head || next.Same(clean) {
		t.Errorf("tree after a commit = %+v, want clean at a new commit", next)
	}
}

func TestReadTreeOfNoRepoIsAnError(t *testing.T) {
	if _, err := ReadTree(context.Background(), t.TempDir()); err == nil {
		t.Error("ReadTree of a plain directory gave no error")
	}
}
