package scheduler

// The real repos and fake GitHub the end-to-end scheduler tests run over,
// shared by the two-repo integration test and the test of a merge during a
// CI fix round, which make test runs.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// realRepo is a clone of a bare remote, with afm's sandboxes over it and a
// fake GitHub that reads the remote.
type realRepo struct {
	name   string // owner/name
	remote string // the bare remote
	clone  string // the operator's clone afm works from
	sbx    *sandbox.Manager
	gh     *fakeGitHub
}

func newRealRepo(t *testing.T, name string) *realRepo {
	t.Helper()
	root := t.TempDir()
	remote, clone, seed := filepath.Join(root, "remote.git"), filepath.Join(root, "clone"), filepath.Join(root, "seed")
	git(t, root, "init", "-q", "--bare", "-b", "main", remote)
	git(t, root, "clone", "-q", remote, seed)
	writeFile(t, filepath.Join(seed, "README.md"), name+"\n")
	git(t, seed, "add", ".")
	git(t, seed, "commit", "-q", "-m", "chore: start "+name)
	git(t, seed, "push", "-q", "origin", "HEAD:main")
	git(t, root, "clone", "-q", remote, clone)
	m, err := sandbox.New(sandbox.Config{Repo: clone, Root: filepath.Join(root, "wt"), Base: "main", Remote: "origin"})
	if err != nil {
		t.Fatal(err)
	}
	return &realRepo{name: name, remote: remote, clone: clone, sbx: m, gh: newFakeGitHub(name, remote)}
}

// publisher ships to this repo: a real push to its remote, and its pull
// requests on its fake GitHub.
func (rr *realRepo) publisher(t *testing.T, tr ship.Tracker) *ship.Publisher {
	t.Helper()
	p, err := ship.New(tr, rr.gh, github.Push, ship.Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: "Done"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// worktreeOf is where the ticket's worktree is in rr. A build started in
// the other repo's finds nothing there, and commitIn fails.
func worktreeOf(rr *realRepo, key string) string {
	return filepath.Join(filepath.Dir(rr.clone), "wt", strings.ToLower(key))
}

// commitIn writes one file in a worktree that must already exist and
// commits it.
func commitIn(dir, file, body, msg string) error {
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("no worktree: %w", err)
	}
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("make %s: %w", file, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", msg}} {
		if out, err := gitCmd(context.Background(), dir, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, out)
		}
	}
	return nil
}

func (r *rig) hasEvent(t *testing.T, key, kind string) bool {
	t.Helper()
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(evs, func(e store.Event) bool { return e.Subject == key && e.Kind == kind })
}

// waitLong is waitFor polling less often, as real git is slower.
func waitLong(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		// Polls state, as waitFor does, so it cannot race.
		time.Sleep(10 * time.Millisecond)
	}
}

// fakeGitHub is GitHub for one repo over its real bare remote: pull
// requests opened on it, CI passing on a branch's pushed head, and merges a
// test makes, as a person would, into the remote's main.
type fakeGitHub struct {
	name   string
	remote string
	mu     sync.Mutex
	prs    []fakePR // PR n is prs[n-1]
	ci     int
	// failing, while set, is a check that fails on every head, as a real
	// failure afm sends to a fix round.
	failing string
}

// fail has check fail on every head from now on; empty passes again.
func (g *fakeGitHub) fail(check string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing = check
}

// count is how many pull requests were opened here, merged ones too.
func (g *fakeGitHub) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.prs)
}

type fakePR struct {
	head, base, title string
	state             github.State
	merge             string
}

func newFakeGitHub(name, remote string) *fakeGitHub {
	return &fakeGitHub{name: name, remote: remote}
}

func (g *fakeGitHub) url(n int) string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", g.name, n)
}

func (g *fakeGitHub) FindOpen(_ context.Context, head string) (github.PR, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, p := range g.prs {
		if p.head == head && p.state == github.Open {
			return github.PR{Number: i + 1, URL: g.url(i + 1)}, true, nil
		}
	}
	return github.PR{}, false, nil
}

// Create refuses a head the remote does not have, as GitHub does.
func (g *fakeGitHub) Create(ctx context.Context, p github.NewPR) (github.PR, error) {
	if _, err := g.headOf(ctx, p.Head); err != nil {
		return github.PR{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prs = append(g.prs, fakePR{head: p.Head, base: p.Base, title: p.Title, state: github.Open})
	return github.PR{Number: len(g.prs), URL: g.url(len(g.prs))}, nil
}

func (g *fakeGitHub) State(_ context.Context, n int) (github.Status, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if n < 1 || n > len(g.prs) {
		return github.Status{}, fmt.Errorf("%s has no pull request %d", g.name, n)
	}
	p := g.prs[n-1]
	return github.Status{State: p.state, MergeCommit: p.merge, URL: g.url(n)}, nil
}

// MarkDraft has nothing to do: this fake's pull requests are never ready.
func (g *fakeGitHub) MarkDraft(context.Context, int) error { return nil }

// CIStatus passes on the head the remote has for the pull request, but
// for the failing check while one is set.
func (g *fakeGitHub) CIStatus(ctx context.Context, n int, _ []string) (github.CIStatus, error) {
	g.mu.Lock()
	if n < 1 || n > len(g.prs) {
		g.mu.Unlock()
		return github.CIStatus{}, fmt.Errorf("%s has no pull request %d", g.name, n)
	}
	head, failing := g.prs[n-1].head, g.failing
	g.ci++
	g.mu.Unlock()
	sha, err := g.headOf(ctx, head)
	if err != nil {
		return github.CIStatus{}, err
	}
	st := github.CIStatus{HeadSHA: sha, Reported: 1}
	if failing != "" {
		st.Failed = []github.FailedCheck{{Name: failing}}
	}
	return st, nil
}

func (g *fakeGitHub) Rerun(context.Context, int64) error { return nil }

func (g *fakeGitHub) RerunFailed(context.Context, []int64) error { return nil }

func (g *fakeGitHub) ReviewComment(context.Context, int, github.FailedCheck) (string, error) {
	return "", nil
}

func (g *fakeGitHub) headOf(ctx context.Context, branch string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", g.remote, "rev-parse", "--verify", "refs/heads/"+branch).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s has no branch %s: %w: %s", g.name, branch, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (g *fakeGitHub) reads() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ci
}

// opened reports whether a pull request for the ticket's branch is open or
// merged here.
func (g *fakeGitHub) opened(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.ContainsFunc(g.prs, func(p fakePR) bool { return strings.Contains(p.head, strings.ToLower(key)) })
}

// merge merges the ticket's pull request into main on the remote, as a
// person pressing the button would.
func (g *fakeGitHub) merge(t *testing.T, key string) {
	t.Helper()
	g.mu.Lock()
	i := slices.IndexFunc(g.prs, func(p fakePR) bool { return strings.Contains(p.head, strings.ToLower(key)) })
	var head string
	if i >= 0 {
		// Copied under mu: Create appends to prs on scheduler goroutines.
		head = g.prs[i].head
	}
	g.mu.Unlock()
	if i < 0 {
		t.Fatalf("%s has no pull request for %s", g.name, key)
	}
	work := filepath.Join(t.TempDir(), "merge")
	git(t, filepath.Dir(work), "clone", "-q", g.remote, work)
	git(t, work, "merge", "-q", "--no-ff", "-m", "Merge "+key, "origin/"+head)
	git(t, work, "push", "-q", "origin", "HEAD:main")
	sha := git(t, work, "rev-parse", "HEAD")
	g.mu.Lock()
	g.prs[i].state, g.prs[i].merge = github.Merged, sha
	g.mu.Unlock()
}

// gitCmd is git in dir with a committer of its own, so no operator config
// is needed.
func gitCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "user.name=afm test", "-c", "user.email=afm@test.invalid"}, args...)...)
	cmd.Dir = dir
	return cmd
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitCmd(t.Context(), dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
