package scheduler

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// pushingWorker builds a ticket as a worker does: it pushes a change to
// README.md on branch of the real remote, and returns the pull request the
// conductor opened from that branch.
type pushingWorker struct {
	t      *testing.T
	repo   *realRepo
	branch string
}

func (pushingWorker) Slots(context.Context) (map[string]int, error) {
	return map[string]int{"ann-mbp": 1}, nil
}

func (w pushingWorker) Build(_ context.Context, _ string, _ tracker.Ticket) (github.PR, error) {
	work := filepath.Join(w.t.TempDir(), "worker")
	git(w.t, filepath.Dir(work), "clone", "-q", w.repo.remote, work)
	git(w.t, work, "checkout", "-q", "-b", w.branch)
	writeFile(w.t, filepath.Join(work, "README.md"), "built by a worker\n")
	git(w.t, work, "commit", "-q", "-am", "feat(app): a worker's build (DEV-1)")
	git(w.t, work, "push", "-q", "origin", w.branch)
	return github.PR{Number: 7, URL: "https://github.com/o/api/pull/7", Branch: w.branch}, nil
}

// A pull request a worker built is waited on with the ticket's key
// and the branch the worker pushed, which is not the branch the conductor's
// own sandboxes would name, so the conductor's check against a moved base
// fetches that branch and finds the conflict.
func TestAWorkerBuiltPullRequestIsCheckedAgainstAMovedBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newRealRepo(t, "o/api")
	r := newRig(t, "DEV-1")
	s := oneRepoScheduler(t, r, repo)
	const branch = "feature/dev-1-from-the-pack"
	s.d.Workers = pushingWorker{t: t, repo: repo, branch: branch}

	res := s.buildOnWorker(ctx, "ann-mbp", dev1, nil)
	if res.err != nil || res.pr == nil {
		t.Fatalf("build on the worker = %+v; want its pull request", res)
	}
	l := newLoop()
	l.results = make(chan result, 1)
	s.collect(ctx, l, res)
	w, ok := l.waiting["DEV-1"]
	if !ok {
		t.Fatal("the worker's pull request is not waited on")
	}
	if w.sb.Key != "DEV-1" || w.sb.Branch != branch {
		t.Fatalf("waited on with key %q and branch %q; want DEV-1 and %q", w.sb.Key, w.sb.Branch, branch)
	}

	// The base moves under the pull request, changing the same line.
	work := filepath.Join(t.TempDir(), "person")
	git(t, filepath.Dir(work), "clone", "-q", repo.remote, work)
	writeFile(t, filepath.Join(work, "README.md"), "changed on main\n")
	git(t, work, "commit", "-q", "-am", "chore: move main")
	git(t, work, "push", "-q", "origin", "HEAD:main")

	if unread := s.fetchBases(ctx, l); len(unread) != 0 {
		t.Fatalf("could not read the base: %v", unread)
	}
	if !s.readConflicts(ctx, l, "DEV-1") {
		t.Fatal("the check against the base failed; want it to fetch the worker's branch")
	}
	if got := l.waiting["DEV-1"].conflicts; !slices.Equal(got, []string{"README.md"}) {
		t.Errorf("conflicts = %v; want README.md, which the base moved under the pull request", got)
	}
}
