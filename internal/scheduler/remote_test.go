package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeRemote is the conductor's way to its workers: each machine builds as
// its function says, pushing to the real remote as a worker would.
type fakeRemote struct {
	t        *testing.T
	mu       sync.Mutex
	builds   map[string]workerBuild
	asked    []string
	branches []string
}

func (f *fakeRemote) Build(_ context.Context, b RemoteBuild) (RemoteResult, error) {
	f.mu.Lock()
	f.asked = append(f.asked, b.Machine)
	f.branches = append(f.branches, b.Branch)
	build := f.builds[b.Machine]
	f.mu.Unlock()
	if build == nil {
		return RemoteResult{}, fmt.Errorf("no machine %s", b.Machine)
	}
	a := build(b)
	return a.res, a.err
}

// workerBuild is how one fake worker builds, and workerSays how it went.
type (
	workerBuild func(RemoteBuild) workerSays
	workerSays  struct {
		res RemoteResult
		err error
	}
)

// CatchUp fast-forwards the worktree to the remote's branch, as the
// conductor's does.
func (f *fakeRemote) CatchUp(ctx context.Context, dir, branch string) error {
	for _, args := range [][]string{
		{"fetch", "-q", "origin", "+refs/heads/" + branch + ":refs/remotes/origin/" + branch},
		{"merge", "-q", "--ff-only", "origin/" + branch},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
	}
	return nil
}

func (f *fakeRemote) machines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// fakeHealth records what the watch is told.
type fakeHealth struct {
	mu             sync.Mutex
	failed, passed []string
}

func (h *fakeHealth) BuildFailed(_ context.Context, machine, ticket string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failed = append(h.failed, machine+":"+ticket)
	return nil
}

func (h *fakeHealth) BuildPassed(_ context.Context, machine, ticket string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.passed = append(h.passed, machine+":"+ticket)
	return nil
}

// placeOn places every ticket on the machines in turn, then the conductor.
type placeOn struct {
	mu       sync.Mutex
	machines []string
}

func (p *placeOn) Place(context.Context, tracker.Ticket) (Place, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.machines) == 0 {
		return Place{Machine: Conductor, Why: "no worker has a free slot"}, nil
	}
	m := p.machines[0]
	p.machines = p.machines[1:]
	return Place{Machine: m, Why: "it has a free slot"}, nil
}

// pushStep commits file on branch over what the remote has, and pushes it,
// as a worker building the ticket does.
func pushStep(t *testing.T, repo *realRepo, branch, file string) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "worker")
	git(t, filepath.Dir(work), "clone", "-q", repo.remote, work)
	if err := exec.Command("git", "-C", work, "fetch", "-q", "origin", branch).Run(); err == nil { //nolint:noctx // a test helper
		git(t, work, "checkout", "-q", "-b", branch, "FETCH_HEAD")
	} else {
		git(t, work, "checkout", "-q", "-b", branch)
	}
	writeFile(t, filepath.Join(work, file), "built by a worker\n")
	git(t, work, "add", ".")
	git(t, work, "commit", "-q", "-m", "feat(app): a worker's step (DEV-1)")
	git(t, work, "push", "-q", "origin", branch)
}

// remoteRig is a run of DEV-1 in a real repo with remote and health, the
// ticket placed by place.
func remoteRig(t *testing.T, place Placement, builds map[string]workerBuild) (*rig, *realRepo, *Scheduler, *fakeRemote, *fakeHealth) {
	t.Helper()
	repo := newRealRepo(t, "o/api")
	r := newRig(t, "DEV-1")
	remote := &fakeRemote{t: t, builds: builds}
	health := &fakeHealth{}
	s := oneRepoScheduler(t, r, repo)
	s.d.Placement, s.d.Remote, s.d.Health = place, remote, health
	return r, repo, s, remote, health
}

// onBranch is whether the remote's branch of DEV-1 holds file.
func onBranch(t *testing.T, repo *realRepo, file string) bool {
	t.Helper()
	files := git(t, repo.remote, "ls-tree", "-r", "--name-only", dev1Branch())
	return slices.Contains(strings.Fields(files), file)
}

var dev1 = tracker.Ticket{Key: "DEV-1", Title: "Show the widgets"}

func dev1Branch() string { return naming.Shapes{}.BranchName(dev1.Key, dev1.Title) }

func builderStarts(r *rig) int {
	r.builder.mu.Lock()
	defer r.builder.mu.Unlock()
	return len(r.builder.starts)
}

// A ticket placed on a worker is built there: the conductor's builder never
// starts, the conductor opens the one pull request from the worker's
// pushed work, and the watch hears the build passed on the worker.
func TestATicketPlacedOnAWorkerIsBuiltThere(t *testing.T) {
	t.Parallel()
	var repo *realRepo
	r, repo, s, remote, health := remoteRig(t, &placeOn{machines: []string{"ann-mbp"}}, map[string]workerBuild{
		"ann-mbp": func(b RemoteBuild) workerSays {
			pushStep(t, repo, b.Branch, "app.txt")
			return workerSays{res: RemoteResult{Done: true, Why: "built on ann-mbp"}}
		},
	})
	ctx := context.Background()
	s.place(ctx, dev1)
	res := s.build(ctx, dev1, nil)
	if res.err != nil || res.pr == nil {
		t.Fatalf("result = %+v; want a pull request", res)
	}
	if n := builderStarts(r); n != 0 {
		t.Errorf("the conductor's builder started %d times; want none", n)
	}
	if got := remote.machines(); !slices.Equal(got, []string{"ann-mbp"}) {
		t.Errorf("handed to %v; want ann-mbp", got)
	}
	if remote.branches[0] != dev1Branch() {
		t.Errorf("the worker built on %q; want the ticket's branch %q", remote.branches[0], dev1Branch())
	}
	if n := repo.gh.count(); n != 1 {
		t.Errorf("pull requests = %d; want 1", n)
	}
	if !onBranch(t, repo, "app.txt") {
		t.Error("the ticket's branch lacks the worker's work")
	}
	if !slices.Equal(health.passed, []string{"ann-mbp:DEV-1"}) {
		t.Errorf("passed = %v; want ann-mbp", health.passed)
	}
}

// A ticket taken back from its worker is handed to another worker with
// capacity, which carries on from the first one's pushed work; the move is
// on the ticket's record and one pull request is opened.
func TestATicketTakenBackGoesToAnotherWorkerWithCapacity(t *testing.T) {
	t.Parallel()
	var repo *realRepo
	r, repo, s, remote, _ := remoteRig(t, &placeOn{machines: []string{"ann-mbp", "bob-mini"}}, map[string]workerBuild{
		"ann-mbp": func(b RemoteBuild) workerSays {
			pushStep(t, repo, b.Branch, "ann.txt")
			return workerSays{err: fmt.Errorf("lease L1: %w: ann-mbp is offline", ErrTakenBack)}
		},
		"bob-mini": func(b RemoteBuild) workerSays {
			pushStep(t, repo, b.Branch, "bob.txt")
			return workerSays{res: RemoteResult{Done: true}}
		},
	})
	ctx := context.Background()
	s.place(ctx, dev1)
	res := s.build(ctx, dev1, nil)
	if res.err != nil || res.pr == nil {
		t.Fatalf("result = %+v; want a pull request", res)
	}
	if got := remote.machines(); !slices.Equal(got, []string{"ann-mbp", "bob-mini"}) {
		t.Errorf("handed to %v; want ann-mbp, then bob-mini", got)
	}
	for _, f := range []string{"ann.txt", "bob.txt"} {
		if !onBranch(t, repo, f) {
			t.Errorf("the ticket's branch lacks %s", f)
		}
	}
	if n := builderStarts(r); n != 0 {
		t.Errorf("the conductor's builder started %d times; want none", n)
	}
	if moved := lastMove(t, r, "DEV-1"); moved.From != "ann-mbp" || moved.To != "bob-mini" || moved.Why == "" {
		t.Errorf("moved = %+v; want from ann-mbp to bob-mini, saying why", moved)
	}
	if n := repo.gh.count(); n != 1 {
		t.Errorf("pull requests = %d; want 1", n)
	}
}

// With no other worker free, a ticket taken back builds on the conductor
// from the worker's last pushed commit.
func TestATicketTakenBackWithNoWorkerFreeResumesOnTheConductor(t *testing.T) {
	t.Parallel()
	var repo *realRepo
	r, repo, s, _, _ := remoteRig(t, &placeOn{machines: []string{"ann-mbp"}}, map[string]workerBuild{
		"ann-mbp": func(b RemoteBuild) workerSays {
			pushStep(t, repo, b.Branch, "worker.txt")
			return workerSays{err: fmt.Errorf("lease L1: %w: ann-mbp is offline", ErrTakenBack)}
		},
	})
	sawWorker := make(chan bool, 1)
	r.builder.onStart = func(key string) {
		_, err := os.Stat(filepath.Join(worktreeOf(repo, key), "worker.txt"))
		sawWorker <- err == nil
		if err := commitIn(worktreeOf(repo, key), "app.txt", "v1\n", "feat(app): finish (DEV-1)"); err != nil {
			t.Errorf("build %s: %v", key, err)
		}
	}
	ctx := context.Background()
	s.place(ctx, dev1)
	res := s.build(ctx, dev1, nil)
	if res.err != nil || res.pr == nil {
		t.Fatalf("result = %+v; want a pull request", res)
	}
	if !<-sawWorker {
		t.Error("the conductor's build did not start from the worker's pushed commit")
	}
	if moved := lastMove(t, r, "DEV-1"); moved.From != "ann-mbp" || moved.To != Conductor {
		t.Errorf("moved = %+v; want from ann-mbp to the conductor", moved)
	}
	if n := repo.gh.count(); n != 1 {
		t.Errorf("pull requests = %d; want 1", n)
	}
}

// A worker that holds its ticket for a person, as its pushed
// commits are out of the repo's shape, has it held: not built on the
// conductor or anywhere else, nor counted against the worker's health,
// and its stall is one no builder can fix, so no architect retries it.
func TestATicketAWorkerHoldsForAPersonIsHeldNotRebuilt(t *testing.T) {
	t.Parallel()
	r, _, s, remote, health := remoteRig(t, &placeOn{machines: []string{"ann-mbp", "bob-mini"}}, map[string]workerBuild{
		"ann-mbp": func(RemoteBuild) workerSays {
			return workerSays{err: fmt.Errorf("%w: DEV-1 on ann-mbp: commits already pushed are out of shape", ErrHeldForPerson)}
		},
	})
	ctx := context.Background()
	s.place(ctx, dev1)
	res := s.build(ctx, dev1, nil)
	if !errors.Is(res.err, ErrHeldForPerson) || res.pr != nil {
		t.Fatalf("result = %+v; want held for a person, with no pull request", res)
	}
	if res.stall == nil || !unfixable(res.stall.cause) || holdKind(res.stall.cause) != HoldPerson {
		t.Errorf("stall = %+v; want one held at once for a person", res.stall)
	}
	if n := builderStarts(r); n != 0 {
		t.Errorf("the conductor's builder started %d times; want none", n)
	}
	if got := remote.machines(); !slices.Equal(got, []string{"ann-mbp"}) {
		t.Errorf("handed to %v; want ann-mbp alone", got)
	}
	if len(health.failed) != 0 {
		t.Errorf("failed = %v; a hold for a person is not a failed build", health.failed)
	}
}

// A build that fails on a worker is told to the watch and built on the
// conductor; passing there is told too, so a worker whose builds fail where
// they pass elsewhere is paused.
func TestABuildFailingOnAWorkerBuildsOnTheConductorAndTellsTheWatch(t *testing.T) {
	t.Parallel()
	var repo *realRepo
	r, repo, s, _, health := remoteRig(t, &placeOn{machines: []string{"ann-mbp"}}, map[string]workerBuild{
		"ann-mbp": func(RemoteBuild) workerSays {
			return workerSays{res: RemoteResult{Why: "Cannot connect to the Docker daemon"}}
		},
	})
	r.builder.onStart = func(key string) {
		if err := commitIn(worktreeOf(repo, key), "app.txt", "v1\n", "feat(app): finish (DEV-1)"); err != nil {
			t.Errorf("build %s: %v", key, err)
		}
	}
	ctx := context.Background()
	s.place(ctx, dev1)
	res := s.build(ctx, dev1, nil)
	if res.err != nil || res.pr == nil {
		t.Fatalf("result = %+v; want a pull request", res)
	}
	if !slices.Equal(health.failed, []string{"ann-mbp:DEV-1"}) || !slices.Equal(health.passed, []string{Conductor + ":DEV-1"}) {
		t.Errorf("failed %v, passed %v; want failed on ann-mbp, passed on the conductor", health.failed, health.passed)
	}
	if moved := lastMove(t, r, "DEV-1"); moved.From != "ann-mbp" || moved.To != Conductor {
		t.Errorf("moved = %+v; want from ann-mbp to the conductor", moved)
	}
}
