package docrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runGit runs git in dir with a fixed identity, failing the test on error.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// fixture is a repository holding docs/prd.md and a clone of it, which is
// what an operator follows.
func fixture(t *testing.T) (origin, clone string) {
	t.Helper()
	root := t.TempDir()
	origin, clone = filepath.Join(root, "origin"), filepath.Join(root, "clone")
	runGit(t, root, "init", "-q", "-b", "main", origin)
	commit(t, origin, "docs/prd.md", "# PRD\n\nVersion 1.0\n")
	runGit(t, root, "clone", "-q", origin, clone)
	return origin, clone
}

func commit(t *testing.T, repo, rel, text string) {
	t.Helper()
	path := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", rel)
	runGit(t, repo, "commit", "-q", "-m", "update "+rel)
}

func TestReadFetchesAndReadsTheUpstreamCopy(t *testing.T) {
	ctx := context.Background()
	origin, clone := fixture(t)
	doc := filepath.Join(clone, "docs", "prd.md")
	if err := Check(ctx, doc); err != nil {
		t.Fatal(err)
	}
	text, err := Read(ctx, doc)
	if err != nil || string(text) != "# PRD\n\nVersion 1.0\n" {
		t.Fatalf("Read = %q, %v", text, err)
	}
	commit(t, origin, "docs/prd.md", "# PRD\n\nVersion 1.1\n")
	head := runGit(t, clone, "rev-parse", "HEAD")
	text, err = Read(ctx, doc)
	if err != nil || string(text) != "# PRD\n\nVersion 1.1\n" {
		t.Fatalf("after a new commit Read = %q, %v; want the upstream's", text, err)
	}
	// The working copy is left as it was: nothing checked out or merged.
	if got := runGit(t, clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved from %s to %s", head, got)
	}
	if on, _ := os.ReadFile(doc); string(on) != "# PRD\n\nVersion 1.0\n" {
		t.Errorf("the working copy's file changed to %q", on)
	}
}

func TestReadFailures(t *testing.T) {
	ctx := context.Background()
	origin, clone := fixture(t)
	doc := filepath.Join(clone, "docs", "prd.md")
	if err := os.RemoveAll(origin); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(ctx, doc); err == nil || !strings.Contains(err.Error(), "fetch") {
		t.Errorf("Read with its remote gone: %v; want a fetch error", err)
	}

	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "a.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Check(ctx, filepath.Join(plain, "a.md")); err == nil || !strings.Contains(err.Error(), "git") {
		t.Errorf("Check outside a repository: %v; want it refused", err)
	}

	_, local := fixture(t)
	runGit(t, local, "branch", "--unset-upstream")
	if err := Check(ctx, filepath.Join(local, "docs", "prd.md")); err == nil || !strings.Contains(err.Error(), "upstream") {
		t.Errorf("Check on a branch with no upstream: %v; want it refused", err)
	}
	if err := Check(ctx, filepath.Join(clone, "docs", "gone.md")); err == nil {
		t.Error("Check of a missing file passed")
	}
}

func TestRootIsTheWorkingCopysTopFolder(t *testing.T) {
	_, clone := fixture(t)
	got, err := Root(context.Background(), filepath.Join(clone, "docs", "prd.md"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(clone)
	if got, _ = filepath.EvalSymlinks(got); got != want {
		t.Errorf("Root = %q, want %q", got, want)
	}
	if _, err := Root(context.Background(), filepath.Join(t.TempDir(), "prd.md")); err == nil {
		t.Error("a file outside git has a root")
	}
}
