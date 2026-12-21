//go:build integration

package sandbox

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// buildRunner builds tag from busybox with marker in /marker, as a pack's
// runner image is built and rebuilt under one tag.
func buildRunner(t *testing.T, tag, marker string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "docker", "build", "-q", "-t", tag, "-")
	cmd.Stdin = strings.NewReader("FROM busybox:1.36\nRUN echo " + marker + " > /marker\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker build %s: %v: %s", tag, err, out)
	}
}

// A stack started on a runner image keeps running its checks on that image
// after the tag is rebuilt with other content, and its pin tag goes with
// the stack.
func TestAStackChecksOnItsPinnedImageAfterTheTagIsRebuilt(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	stamp := strings.ToLower(time.Now().Format("150405"))
	tag := "afm-it-runner-" + stamp + ":latest"
	buildRunner(t, tag, "first")
	t.Cleanup(func() { _ = runDocker("image", "rm", tag) })

	f := newFixture(t)
	writeFile(t, f.operator, "compose.yaml", idleStack)
	git(t, f.operator, "add", "compose.yaml")
	git(t, f.operator, "commit", "-q", "-m", "idle stack")
	git(t, f.operator, "push", "-q", "origin", "main")
	m, err := New(Config{
		Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afmpin" + stamp,
		Stack: &Stack{WaitTimeout: 2 * time.Minute, Runner: &Runner{Image: tag}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(m.Close)
	sb, err := m.Create(ctx, "DEV-1", "pinned")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = m.Ready(context.Background(), sb) })
	repo := pinRepo + sb.Project

	buildRunner(t, tag, "second")
	// Nothing names the old image now but afm's pin tag; a prune would take
	// it, as Docker Desktop's containerd store does on its own.
	_ = runDocker("image", "prune", "-f")

	rc, err := m.StackCheck(ctx, sb.Key, "marker", "cat /marker", "gate", time.Minute)
	if err != nil {
		t.Fatalf("StackCheck: %v", err)
	}
	if !rc.Passed || strings.TrimSpace(rc.Output) != "first" {
		t.Errorf("check = %+v, want it to pass on the pinned image, printing first", rc)
	}
	if rc.ImageChanged != "" {
		t.Errorf("image changed = %q, want the pinned image kept", rc.ImageChanged)
	}
	if got := dockerOut(t, "image", "ls", "-q", repo); got == "" {
		t.Errorf("no %s tag while the stack is up", repo)
	}

	if err := m.Ready(ctx, sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if got := dockerOut(t, "image", "ls", "-q", repo); got != "" {
		t.Errorf("%s still tagged after teardown: %s", repo, got)
	}
}
