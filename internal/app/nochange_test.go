package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The conductor reads a worker's pushed head from its own clone, which has
// never seen the branch.
func TestUnchangedOnRemoteReadsAPushedBranch(t *testing.T) {
	root := t.TempDir()
	remote, clone, worker := filepath.Join(root, "remote.git"), filepath.Join(root, "clone"), filepath.Join(root, "worker")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t.invalid"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(root, "init", "-q", "--bare", "-b", "main", remote)
	run(root, "clone", "-q", remote, worker)
	run(worker, "commit", "-q", "--allow-empty", "-m", "first")
	run(worker, "push", "-q", "origin", "HEAD:main")
	run(root, "clone", "-q", remote, clone)
	run(worker, "checkout", "-q", "-b", "afm/dev-7")
	run(worker, "commit", "-q", "--allow-empty", "-m", "chore: ran it")
	run(worker, "push", "-q", "origin", "afm/dev-7")

	read := unchangedOnRemote(clone, remote, "main")
	commits, same, err := read(context.Background(), "afm/dev-7", run(worker, "rev-parse", "HEAD"))
	if err != nil || !same || !slices.Equal(commits, []string{"chore: ran it"}) {
		t.Fatalf("empty branch: %q, %v, %v; want unchanged with its commit", commits, same, err)
	}
	if err := os.WriteFile(filepath.Join(worker, "fix.txt"), []byte("fixed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(worker, "add", "fix.txt")
	run(worker, "commit", "-q", "-m", "fix: a file")
	run(worker, "push", "-q", "origin", "afm/dev-7")
	if _, same, err := read(context.Background(), "afm/dev-7", run(worker, "rev-parse", "HEAD")); err != nil || same {
		t.Errorf("with a file: unchanged %v, %v; want changed", same, err)
	}
	// A worker that pushed nothing: its head is read against the base alone.
	if commits, same, err := read(context.Background(), "", run(clone, "rev-parse", "HEAD")); err != nil || !same || len(commits) != 0 {
		t.Errorf("nothing pushed: %q, %v, %v; want unchanged with no commit", commits, same, err)
	}
	if _, _, err := read(context.Background(), "", ""); err == nil {
		t.Error("no head: want an error")
	}
	if _, _, err := read(context.Background(), "afm/gone", "HEAD"); err == nil {
		t.Error("a branch the remote lacks: want an error")
	}
}
