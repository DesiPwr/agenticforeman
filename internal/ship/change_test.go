package ship

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commitFile(t *testing.T, dir, path, subject string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(subject+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", subject)
}

func TestGitChangeReadsTheBranchesCommitsAndFiles(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	commitFile(t, dir, "README.md", "chore: start")
	gitIn(t, dir, "checkout", "-q", "-b", "afm/xy-4166")
	commitFile(t, dir, "orbit/clock_test.go", "test(orbit): pin the clock")
	commitFile(t, dir, "utils/rand_test.go", "test(utils): seed it")
	gitIn(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "api/later.go", "feat(api): on main since")
	gitIn(t, dir, "checkout", "-q", "afm/xy-4166")
	gitIn(t, dir, "merge", "-q", "--no-edit", "main")

	ch, err := GitChange("main")(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"test(orbit): pin the clock", "test(utils): seed it"}; !slices.Equal(slices.Sorted(slices.Values(ch.Commits)), want) {
		t.Errorf("commits = %q, want %q", ch.Commits, want)
	}
	if want := []string{"orbit/clock_test.go", "utils/rand_test.go"}; !slices.Equal(ch.Files, want) {
		t.Errorf("files = %q, want %q", ch.Files, want)
	}
	if _, err := GitChange("nope")(context.Background(), dir); err == nil {
		t.Error("an unknown base: want an error")
	}
	if _, err := GitChange("-x")(context.Background(), dir); err == nil {
		t.Error("an option-like base: want an error")
	}
}
