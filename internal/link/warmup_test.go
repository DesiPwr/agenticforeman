package link

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// blockingStacks records each stack build, which runs until it is stopped.
type blockingStacks struct {
	mu      sync.Mutex
	started []string
	stopped []string
}

func (b *blockingStacks) Build(ctx context.Context, dir, stack string) error {
	b.mu.Lock()
	b.started = append(b.started, filepath.Join(dir, stack))
	b.mu.Unlock()
	<-ctx.Done()
	b.mu.Lock()
	b.stopped = append(b.stopped, filepath.Join(dir, stack))
	b.mu.Unlock()
	return fmt.Errorf("build stopped: %w", ctx.Err())
}

func (b *blockingStacks) counts() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.started), len(b.stopped)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

func TestWarmUpRunsOnlyWhileIdleAndStopsWhenWorkArrives(t *testing.T) {
	remote := bareRemote(t, gitRepo(t, map[string]string{"compose.yaml": "services: {}\n"}))
	root := t.TempDir()
	stacks := &blockingStacks{}
	w := &Warmer{Root: root, Repos: func() []Repo { return []Repo{{Name: "acme/web", Remote: remote, Stack: "compose.yaml"}} }, Stacks: stacks, Every: 5 * time.Millisecond}
	var busy atomic.Int64
	busy.Store(1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.RunWhenIdle(ctx, func() int { return int(busy.Load()) }); close(done) }()
	defer func() { cancel(); <-done }()

	time.Sleep(100 * time.Millisecond) // twenty polls while busy
	clone := filepath.Join(root, "acme", "web")
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Fatalf("warm-up cloned while the worker had work: %v", err)
	}
	if started, _ := stacks.counts(); started != 0 {
		t.Fatal("warm-up built a stack while the worker had work")
	}

	busy.Store(0)
	eventually(t, "the idle worker clones its repo and builds its stack", func() bool { s, _ := stacks.counts(); return s == 1 })
	if _, err := os.Stat(filepath.Join(clone, "compose.yaml")); err != nil {
		t.Fatalf("the repo was not cloned: %v", err)
	}
	busy.Store(1)
	eventually(t, "the stack build stops when work arrives", func() bool { _, s := stacks.counts(); return s == 1 })
	eventually(t, "warm-up says it stopped", func() bool { return !w.Warm() })
}

// countingStacks counts stack builds, each finishing at once.
type countingStacks struct{ n atomic.Int64 }

func (c *countingStacks) Build(context.Context, string, string) error { c.n.Add(1); return nil }

// Clones of one repo into one warm folder at once (the warmer's round and
// a ticket's build) all end with a whole clone there: none fails on the
// folder another is filling, and none leaves a half-made folder another
// then uses.
func TestClonesOfOneRepoAtOnceAllEndWithAWholeClone(t *testing.T) {
	t.Parallel()
	remote := bareRemote(t, gitRepo(t, map[string]string{"README": "x\n"}))
	ctx := context.Background()
	for round := range 5 {
		dir := filepath.Join(t.TempDir(), "acme", "web")
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			wg.Go(func() { errs[i] = CloneInto(ctx, remote, dir) })
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d clone %d: %v", round, i, err)
			}
		}
		if out := git(t, dir, "rev-parse", "origin/main"); out == "" {
			t.Fatalf("round %d: no origin/main in the clone", round)
		}
		left, err := os.ReadDir(filepath.Dir(dir))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 1 {
			t.Errorf("round %d: the warm-up folder holds %d entries, want only the clone", round, len(left))
		}
	}
}

// A clone into a folder that already holds one keeps it as it is, and a
// remote that cannot be cloned is an error that leaves nothing behind.
func TestCloneIntoAWholeCloneKeepsIt(t *testing.T) {
	t.Parallel()
	remote := bareRemote(t, gitRepo(t, map[string]string{"README": "x\n"}))
	dir := filepath.Join(t.TempDir(), "web")
	ctx := context.Background()
	if err := CloneInto(ctx, remote, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mine"), []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CloneInto(ctx, remote, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mine")); err != nil {
		t.Errorf("the clone there was replaced: %v", err)
	}
	root := t.TempDir()
	if err := CloneInto(ctx, filepath.Join(root, "none.git"), filepath.Join(root, "x", "web")); err == nil {
		t.Error("a clone of a missing remote succeeded")
	}
	if left, _ := os.ReadDir(filepath.Join(root, "x")); len(left) != 0 {
		t.Errorf("a failed clone left %d entries behind", len(left))
	}
}

func TestAWarmWorkerFetchesRatherThanClonesAndRestsBetweenRounds(t *testing.T) {
	repo := gitRepo(t, map[string]string{"compose.yaml": "services: {}\n"})
	remote := bareRemote(t, repo)
	root := t.TempDir()
	stacks := &countingStacks{}
	w := &Warmer{Root: root, Repos: func() []Repo {
		return []Repo{{Name: "acme/web", Remote: remote, Stack: "compose.yaml"}, {Name: "acme/api", Remote: remote}}
	}, Stacks: stacks}
	ctx := context.Background()
	if err := w.Round(ctx); err != nil {
		t.Fatal(err)
	}
	head := commitFiles(t, repo, map[string]string{"README": "new\n"})
	git(t, repo, "push", "-q", remote, "main")
	if err := w.Round(ctx); err != nil {
		t.Fatal(err)
	}
	if got := git(t, filepath.Join(root, "acme", "web"), "rev-parse", "origin/main"); got != head {
		t.Errorf("the warm clone is at %s, want the remote's %s", got, head)
	}
	if n := stacks.n.Load(); n != 2 {
		t.Errorf("%d stack builds, want one per round for the repo with a stack", n)
	}
	if err := (&Warmer{Root: root, Repos: func() []Repo { return []Repo{{Name: "../escape", Remote: remote}} }}).Round(ctx); err == nil {
		t.Error("a repo name leaving the warm-up folder was cloned")
	}
}
