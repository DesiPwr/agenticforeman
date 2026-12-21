//go:build integration

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// idleStack is one service with nothing to wait for: the test is about the
// check runner, not the services.
const idleStack = `services:
  idle:
    image: alpine:3
    command: ["sleep", "3600"]
`

// gitRunner builds a runner image with git and sh. alpine/git's entrypoint
// is git, which would swallow the runner's sh -c, so this one has none.
func gitRunner(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine/git:latest\nENTRYPOINT []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	image := "afm-git-runner:test"
	if out, err := exec.CommandContext(t.Context(), "docker", "build", "-q", "-t", image, dir).CombinedOutput(); err != nil {
		t.Fatalf("build the git runner: %v: %s", err, out)
	}
	return image
}

func TestInStackGitSeesTheBranchsChangeAndCannotWriteTheClone(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	f := newFixture(t)
	writeFile(t, f.operator, "compose.yaml", idleStack)
	git(t, f.operator, "add", "compose.yaml")
	git(t, f.operator, "commit", "-q", "-m", "idle stack")
	git(t, f.operator, "push", "-q", "origin", "main")
	m, err := New(Config{
		Repo: f.operator, Root: f.root, Base: "main", Remote: "origin",
		Run: "afmgit" + strings.ToLower(time.Now().Format("150405")),
		Stack: &Stack{
			WaitTimeout: 2 * time.Minute,
			Runner:      &Runner{Image: gitRunner(t)},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(m.Close)
	sb := createAll(ctx, t, m, "DEV-8")[0]
	t.Cleanup(func() { _ = m.Ready(context.Background(), sb) })

	setIdentity(t, sb.Dir)
	writeFile(t, sb.Dir, "changed.txt", "the ticket's change\n")
	git(t, sb.Dir, "add", "changed.txt")
	git(t, sb.Dir, "commit", "-q", "-m", "the ticket's change")
	head := git(t, sb.Dir, "rev-parse", "HEAD")

	rc := inStack(ctx, t, m, sb, "git -C "+sb.Dir+" diff --name-only origin/main...HEAD")
	if !rc.Passed || strings.TrimSpace(rc.Output) != "changed.txt" {
		t.Errorf("in-stack git diff = %+v, want changed.txt", rc)
	}

	gitDir := git(t, sb.Dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	for _, cmd := range []string{
		"git -C " + sb.Dir + " update-ref refs/heads/main HEAD",
		"git -C " + sb.Dir + " commit -q --allow-empty -m from-the-stack",
		"touch " + gitDir + "/objects/afm-was-here",
	} {
		if rc := inStack(ctx, t, m, sb, cmd); rc.Passed {
			t.Errorf("%q passed in the stack, want the clone's git directory read only", cmd)
		}
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s from the stack, want %s", got, head)
	}
	if got, want := git(t, f.operator, "rev-parse", "main"), git(t, f.operator, "rev-parse", "origin/main"); got != want {
		t.Errorf("the clone's main moved to %s from the stack, want %s", got, want)
	}
	if exists(filepath.Join(gitDir, "objects", "afm-was-here")) {
		t.Error("a check wrote into the clone's objects")
	}
}
