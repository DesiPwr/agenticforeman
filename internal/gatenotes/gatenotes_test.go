package gatenotes

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoWithWorktree makes a repo with one commit and a worktree of it,
// and returns both directories.
func repoWithWorktree(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = t.TempDir()
	wt = filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "one")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "afm/dev-1", wt)
	return repo, wt
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Claude Code refuses an agent's writes inside any .git folder, whatever
// its allow rules or a hook say, so the notes live outside both the
// worktree and the git directory, in one folder per repo and ticket.
func TestNotesIsOutsideTheGitDirAndTheWorktree(t *testing.T) {
	base := t.TempDir()
	t.Setenv("AFM_GATE_DIR", base)
	repo, wt := repoWithWorktree(t)
	dir, err := Notes(t.Context(), wt, "DEV-1")
	if err != nil {
		t.Fatalf("Notes: %v", err)
	}
	if !Inside(dir, base) || filepath.Base(dir) != "notes" || filepath.Base(filepath.Dir(dir)) != "dev-1" {
		t.Fatalf("notes = %s, want <%s>/<repo>/dev-1/notes", dir, base)
	}
	if strings.Contains(dir, string(filepath.Separator)+".git") {
		t.Fatalf("notes = %s, want it outside any .git folder", dir)
	}
	fromRepo, err := Notes(t.Context(), repo, "DEV-1")
	if err != nil || fromRepo != dir {
		t.Fatalf("notes from the main checkout = %s, %v; want the worktree's %s", fromRepo, err, dir)
	}
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, t.TempDir(), "init", "-q", other)
	if theirs, err := Notes(t.Context(), other, "DEV-1"); err != nil || theirs == dir {
		t.Fatalf("another repo's notes = %s, %v; want a folder of its own", theirs, err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("notes folder not made: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "round1.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := gitIn(t, wt, "status", "--porcelain"); st != "" {
		t.Fatalf("notes show in the worktree: %q", st)
	}
}

func TestNotesSurviveTheWorktreeGoingAndAreRemovedWithTheTicket(t *testing.T) {
	t.Setenv("AFM_GATE_DIR", t.TempDir())
	repo, wt := repoWithWorktree(t)
	ctx := context.Background()
	dir, err := Notes(ctx, wt, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	// Notes an older afm left in the git directory go with the ticket too.
	legacy := filepath.Join(repo, ".git", "afm", "gate", "dev-1", "notes")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "n.md"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A restart or a fresh worktree on the branch finds the same notes.
	gitIn(t, repo, "worktree", "remove", "--force", wt)
	gitIn(t, repo, "worktree", "add", "-q", wt, "afm/dev-1")
	again, err := Notes(ctx, wt, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(again, "n.md")); err != nil || string(b) != "kept" {
		t.Fatalf("notes after a new worktree = %q, %v", b, err)
	}
	if err := Remove(ctx, repo, "DEV-1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(again); !os.IsNotExist(err) {
		t.Fatalf("notes still there after Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(legacy)); !os.IsNotExist(err) {
		t.Fatalf("old notes in the git directory still there after Remove: %v", err)
	}
	if err := Remove(ctx, repo, "DEV-1"); err != nil {
		t.Fatalf("Remove of nothing: %v", err)
	}
}

func TestWriteRanListsOnlyPassedChecksOnTheCommit(t *testing.T) {
	t.Setenv("AFM_GATE_DIR", t.TempDir())
	_, wt := repoWithWorktree(t)
	head := gitIn(t, wt, "rev-parse", "HEAD")
	path, err := WriteRan(t.Context(), wt, "DEV-1", head, []Ran{
		{Name: "make lint", Command: "make lint", Commit: head, Passed: true},
		{Name: "make test", Command: "make test", Commit: head, Passed: false},
		{Name: "make old", Command: "make old", Commit: "0000000", Passed: true},
	})
	if err != nil {
		t.Fatalf("WriteRan: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got RanFile
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if got.Commit != head || got.Result != "passed" || len(got.Checks) != 1 || got.Checks[0] != (Check{Name: "make lint", Command: "make lint"}) {
		t.Fatalf("ran-checks = %+v, want only make lint on %s", got, head)
	}
}

func TestInside(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/r/.git/afm/gate/dev-1/notes/a.md", true},
		{"/r/.git/afm/gate/dev-1/notes/sub/b.md", true},
		{"/r/.git/afm/gate/dev-1/notes", false},
		{"/r/.git/afm/gate/dev-1/notes/../ran-checks.json", false},
		{"/r/.git/afm/gate/dev-1/notesx/a", false},
		{"notes/a.md", false},
	} {
		if got := Inside(c.path, "/r/.git/afm/gate/dev-1/notes"); got != c.want {
			t.Errorf("Inside(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
