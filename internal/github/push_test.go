package github

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mustBeAbs(t *testing.T, dir string) {
	t.Helper()
	if !filepath.IsAbs(dir) {
		t.Fatalf("refusing to use %q: not an absolute path", dir)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	mustBeAbs(t, dir)
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, file, body string) {
	t.Helper()
	mustBeAbs(t, dir)
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", file)
	gitT(t, dir, "commit", "-q", "-m", body)
}

// remoteAndClone makes a bare remote and a clone with one commit on branch.
func remoteAndClone(t *testing.T, branch string) (remote, clone string) {
	t.Helper()
	base := t.TempDir()
	remote = filepath.Join(base, "remote.git")
	clone = filepath.Join(base, "clone")
	gitT(t, base, "init", "-q", "--bare", "-b", "main", remote)
	gitT(t, base, "clone", "-q", remote, clone)
	commit(t, clone, "a.txt", "first")
	gitT(t, clone, "push", "-q", "origin", "main")
	gitT(t, clone, "switch", "-q", "-c", branch)
	commit(t, clone, "b.txt", "work")
	return remote, clone
}

func TestPush(t *testing.T) {
	t.Parallel()
	remote, clone := remoteAndClone(t, "afm/dev-1-x")
	if err := Push(context.Background(), clone, "origin", "afm/dev-1-x"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got, want := gitT(t, remote, "rev-parse", "refs/heads/afm/dev-1-x"), gitT(t, clone, "rev-parse", "HEAD"); got != want {
		t.Errorf("remote branch at %s, want %s", got, want)
	}
	// A second push of new work is a plain fast-forward.
	commit(t, clone, "c.txt", "more")
	if err := Push(context.Background(), clone, "origin", "afm/dev-1-x"); err != nil {
		t.Fatalf("second Push: %v", err)
	}
}

func TestPushNeverForces(t *testing.T) {
	t.Parallel()
	remote, clone := remoteAndClone(t, "afm/dev-2-x")
	if err := Push(context.Background(), clone, "origin", "afm/dev-2-x"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	// History diverges: the remote has a commit the clone does not.
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, filepath.Dir(other), "clone", "-q", "-b", "afm/dev-2-x", remote, other)
	commit(t, other, "d.txt", "someone else")
	gitT(t, other, "push", "-q", "origin", "afm/dev-2-x")
	theirs := gitT(t, remote, "rev-parse", "refs/heads/afm/dev-2-x")
	commit(t, clone, "e.txt", "ours")

	err := Push(context.Background(), clone, "origin", "afm/dev-2-x")
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
	if got := gitT(t, remote, "rev-parse", "refs/heads/afm/dev-2-x"); got != theirs {
		t.Errorf("remote moved to %s; a rejected push must leave it at %s", got, theirs)
	}
}

func TestRefuseHistoryRewrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		args []string
		ok   bool
	}{
		{args: []string{"push", "origin", "refs/heads/b:refs/heads/b"}, ok: true},
		{args: []string{"push", "--force", "origin", "b"}},
		{args: []string{"push", "-f", "origin", "b"}},
		{args: []string{"push", "--force-with-lease", "origin", "b"}},
		{args: []string{"push", "--force-with-lease=b:abc", "origin", "b"}},
		{args: []string{"push", "--force-if-includes", "origin", "b"}},
		{args: []string{"push", "--mirror", "origin"}},
		{args: []string{"push", "--delete", "origin", "b"}},
		{args: []string{"push", "-d", "origin", "b"}},
		{args: []string{"push", "--prune", "origin"}},
		{args: []string{"push", "origin", "+b"}},
		{args: []string{"push", "origin", "+refs/heads/b:refs/heads/b"}},
		{args: []string{"push", "origin", ":b"}},
		{args: []string{"rebase", "main"}},
		{args: []string{"pull", "--rebase"}},
		{args: []string{"-c", "x=y", "rebase", "main"}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			err := refuseHistoryRewrite(tt.args)
			if tt.ok && err != nil {
				t.Errorf("refused a plain push: %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrHistoryRewrite) {
				t.Errorf("err = %v, want ErrHistoryRewrite", err)
			}
		})
	}
}

// prePush installs a pre-push hook in clone that prints noise in colour,
// then says why on stderr and refuses the push.
func prePush(t *testing.T, clone, why string) {
	t.Helper()
	hook := "#!/bin/sh\n" +
		"i=0\nwhile [ $i -lt 200 ]; do printf '\\033[1;34mINFO\\033[0m scanning file %d of 200\\r\\n' $i; i=$((i+1)); done\n" +
		"printf '\\033[31m" + why + "\\033[0m\\n' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", "pre-push"), []byte(hook), 0o700); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
}

// A repo's pre-push hook refusing the branch as it does not merge cleanly
// into the base is told apart from any other refusal, and its output comes
// back with the colour codes gone and cut to the lines that say why, not
// the hook's whole log, as 11,000 characters can be.
func TestPushRefusedByAPrePushHook(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		why       string
		mergeable bool
	}{
		{name: "does not merge cleanly", why: "sonar failed: the change does not merge cleanly into origin/staging"},
		{name: "merge conflict", why: "error: merge conflict with origin/main in a.txt"},
		{name: "lint", why: "lint failed: 3 problems", mergeable: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkHookRefusal(t, tt.why, !tt.mergeable)
		})
	}
}

// checkHookRefusal pushes past a pre-push hook that refuses saying why,
// and checks the error is ErrNotMergeable when notMergeable, and says why
// in a few clean lines.
func checkHookRefusal(t *testing.T, why string, notMergeable bool) {
	t.Helper()
	remote, clone := remoteAndClone(t, "afm/dev-4-x")
	prePush(t, clone, why)
	err := Push(context.Background(), clone, "origin", "afm/dev-4-x")
	if err == nil {
		t.Fatal("Push succeeded past a refusing pre-push hook")
	}
	if got := errors.Is(err, ErrNotMergeable); got != notMergeable {
		t.Errorf("errors.Is(err, ErrNotMergeable) = %v, want %v: %v", got, notMergeable, err)
	}
	msg := err.Error()
	if strings.Contains(msg, "\x1b") || !strings.Contains(msg, why) {
		t.Errorf("err = %q, want the hook's reason with no colour codes", msg)
	}
	if strings.Contains(msg, "scanning file 3 of") || len(msg) > 1000 {
		t.Errorf("err is %d characters: %q, want it cut to the lines that say why", len(msg), msg)
	}
	if out := gitT(t, remote, "branch", "--list", "afm/dev-4-x"); out != "" {
		t.Errorf("remote has the branch %q after the hook refused it", out)
	}
}

func TestPushRefusesBadBranches(t *testing.T) {
	t.Parallel()
	_, clone := remoteAndClone(t, "afm/dev-3-x")
	for _, branch := range []string{"", "+afm/dev-3-x", ":afm/dev-3-x", "a b", "-f", "x:y"} {
		if err := Push(context.Background(), clone, "origin", branch); err == nil {
			t.Errorf("Push(%q) succeeded, want an error", branch)
		}
	}
}
