package fleet_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// gitIn runs git in dir and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes what in dir's work file, commits it and returns the commit.
func commit(t *testing.T, dir, what string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte(what+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "work.txt")
	gitIn(t, dir, "commit", "-q", "-m", what)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// pullRequests stands in for GitHub: it opens one pull request per branch
// and counts every one opened.
type pullRequests struct {
	mu     sync.Mutex
	opened []string
}

func (p *pullRequests) open(branch string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opened = append(p.opened, branch)
}

func (p *pullRequests) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.opened)
}

// publish is what a worker does to push its branch and open its pull
// request: it asks the conductor first, and does neither when refused.
func publish(ctx context.Context, w *fleet.CheckIns, l string, dir, branch string, prs *pullRequests) error {
	if err := w.MayPublish(ctx, l, workerproto.PublishBranch); err != nil {
		return err //nolint:wrapcheck // a test helper
	}
	cmd := exec.CommandContext(ctx, "git", "push", "-q", "origin", "HEAD:"+branch)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return &exec.ExitError{Stderr: out}
	}
	if err := w.MayPublish(ctx, l, workerproto.PublishPullRequest); err != nil {
		return err //nolint:wrapcheck // a test helper
	}
	prs.open(branch)
	return nil
}

// The worker comes back after its ticket was taken back: before and after
// its first check-in its push and pull request are refused, the branch
// stays at the conductor's work, which resumed from the worker's last
// push, and only one pull request ever exists. A regression test for an
// order where the returning machine published first.
func TestAReturningWorkerCannotPushOrOpenAPullRequestForWorkTakenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, nil)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	gitIn(t, base, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(base, "seed")
	gitIn(t, base, "clone", "-q", remote, seed)
	commit(t, seed, "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:main")
	const branch = "afm/dev-7"
	prs := &pullRequests{}

	l := w.grant("DEV-7")
	w.checkIn()
	worker := filepath.Join(base, "worker")
	gitIn(t, base, "clone", "-q", remote, worker)
	pushed := commit(t, worker, "worker's first step")
	if err := w.worker.MayPublish(w.ctx, l.ID, workerproto.PublishBranch); err != nil {
		t.Fatalf("the lease's holder may not push: %v", err)
	}
	gitIn(t, worker, "push", "-q", "origin", "HEAD:"+branch)

	w.partitionFor(fleet.DefaultTimeout + 10*time.Second)
	if w.live(l.ID) {
		t.Fatal("the lease is still live past the timeout")
	}

	// The conductor resumes from the last pushed commit and publishes.
	conductor := filepath.Join(base, "conductor")
	gitIn(t, base, "clone", "-q", "-b", branch, remote, conductor)
	if got := gitIn(t, conductor, "rev-parse", "HEAD"); got != pushed {
		t.Fatalf("the conductor resumed from %s; want the worker's last push %s", got, pushed)
	}
	done := commit(t, conductor, "conductor's finish")
	gitIn(t, conductor, "push", "-q", "origin", "HEAD:"+branch)
	prs.open(branch)

	// Back before its first check-in, then after it: refused both times.
	// Its late step sits on the branch as it is now, so git alone would
	// take the push; only the conductor's refusal stops it.
	gitIn(t, worker, "fetch", "-q", "origin")
	gitIn(t, worker, "reset", "-q", "--hard", "origin/"+branch)
	commit(t, worker, "worker's late step")
	if err := publish(w.ctx, w.worker, l.ID, worker, branch, prs); err == nil {
		t.Error("the returning worker published before its first check-in")
	}
	w.checkIn()
	if err := publish(w.ctx, w.worker, l.ID, worker, branch, prs); err == nil {
		t.Error("the returning worker published after its first check-in")
	}
	if got := gitIn(t, remote, "rev-parse", branch); got != done {
		t.Errorf("the branch is at %s; want the conductor's %s", got, done)
	}
	if n := prs.count(); n != 1 {
		t.Errorf("%d pull requests were opened; want one", n)
	}
}
