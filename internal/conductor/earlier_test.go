package conductor

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Pull reads a pull request fake GitHub was given.
func (f *fakePRs) Pull(_ context.Context, n int) (github.Pull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.pulls[n]
	if !ok {
		return github.Pull{}, fmt.Errorf("pull request %d: %w", n, github.ErrNotFound)
	}
	return p, nil
}

// FindOpen finds the pull request open from head that fake GitHub was
// given.
func (f *fakePRs) FindOpen(_ context.Context, head string) (github.PR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.open[head]
	return pr, ok, nil
}

// pushOn pushes a commit on branch of remote, as a worker's builder turn
// does, and returns its head.
func pushOn(t *testing.T, remote, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(dir), "clone", "-q", remote, dir)
	git(t, dir, "checkout", "-q", "-b", branch)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "build "+branch)
	git(t, dir, "push", "-q", "origin", branch)
	return git(t, dir, "rev-parse", "HEAD")
}

// a ticket with earlier work is granted on its pushed branch, the
// grant naming that branch and its open pull request, and the brief telling
// the new builder of it, the pull request's description included. Once
// built, the conductor keeps that pull request rather than open another.
func TestAGrantOfEarlierWorkNamesItsBranchAndPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	f.prs.pulls = map[int]github.Pull{12: {Number: 12, State: github.Open, URL: "https://github.com/acme/web/pull/12",
		Body: "Lists the widgets, paging still to do."}}
	const branch = "afm/dev-7-show-the-widgets"
	o := scheduler.WorkOrder{Earlier: &scheduler.Earlier{Branch: branch, PR: 12, Findings: []string{"must-fix a.go:3: nil map write"}}}
	done := make(chan built, 1)
	go func() {
		pr, err := f.rw.BuildOrdered(ctx, "ann", ticket, o)
		done <- built{pr, err}
	}()

	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if g.Plan.Branch != branch {
		t.Errorf("plan branch = %q; want the earlier work's %q", g.Plan.Branch, branch)
	}
	if g.Earlier == nil || g.Earlier.Branch != branch || g.Earlier.PR != 12 || g.Earlier.URL != "https://github.com/acme/web/pull/12" {
		t.Fatalf("grant's earlier work = %+v; want %s with pull request 12", g.Earlier, branch)
	}
	for _, want := range []string{"pull request 12", branch, "Lists the widgets, paging still to do.", "nil map write"} {
		if !strings.Contains(g.Brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, g.Brief)
		}
	}

	head := pushOn(t, f.remote, branch)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: branch, Head: head, Why: "Paging added."}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	b := wait(t, done)
	if b.err != nil || b.pr.Number != 12 || b.pr.Branch != branch {
		t.Fatalf("Build = %+v, %v; want the open pull request 12 from %s", b.pr, b.err, branch)
	}
	if n := f.prs.count(); n != 0 {
		t.Errorf("opened %d pull requests; want none, as 12 is open", n)
	}
	if got := f.kinds(t); !slices.Contains(got, EventPRKept) || slices.Contains(got, EventPROpened) {
		t.Errorf("events = %v; want %s and no %s", got, EventPRKept, EventPROpened)
	}
	if _, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Error("the worker still holds the ticket once built")
	}
}

// a worker build whose grant names no earlier work, of a branch
// that already has a pull request open (a ticket resumed into a new run
// before afm took up its earlier work), keeps that pull request rather
// than fail on gh pr create, and ends the lease.
func TestPublishKeepsAPullRequestOpenOnTheBranchTheGrantDidNotName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	f.prs.open = map[string]github.PR{"afm/dev-7": {Number: 12, URL: "https://github.com/acme/web/pull/12"}}
	done := f.build("ann")

	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if g.Earlier != nil {
		t.Fatalf("grant's earlier work = %+v; want none, so publish finds the open one itself", g.Earlier)
	}
	head := pushBranch(t, f.remote)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: head, Why: "It lists the widgets."}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	b := wait(t, done)
	if b.err != nil || b.pr.Number != 12 || b.pr.URL != "https://github.com/acme/web/pull/12" || b.pr.Branch != "afm/dev-7" {
		t.Fatalf("Build = %+v, %v; want the open pull request 12 from afm/dev-7 kept", b.pr, b.err)
	}
	if n := f.prs.count(); n != 0 {
		t.Errorf("opened %d pull requests; want none, as 12 is open", n)
	}
	if got := f.kinds(t); !slices.Contains(got, EventPRKept) || slices.Contains(got, EventPROpened) {
		t.Errorf("events = %v; want %s and no %s", got, EventPRKept, EventPROpened)
	}
	if _, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Error("the worker still holds the ticket once built")
	}
}

// a base update round's grant tells the worker to merge the base
// into the branch before its builder runs.
func TestAGrantOfABaseRoundAsksForTheBaseMergedFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	f.prs.pulls = map[int]github.Pull{12: {Number: 12, State: github.Open, URL: "https://github.com/acme/web/pull/12"}}
	const branch = "afm/dev-7-show-the-widgets"
	o := scheduler.WorkOrder{Earlier: &scheduler.Earlier{Branch: branch, PR: 12, MergeBase: true}}
	done := make(chan built, 1)
	go func() {
		pr, err := f.rw.BuildOrdered(ctx, "ann", ticket, o)
		done <- built{pr, err}
	}()
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if g.Earlier == nil || !g.Earlier.MergeBase {
		t.Errorf("grant's earlier work = %+v; want the base merged first", g.Earlier)
	}
	head := pushOn(t, f.remote, branch)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: branch, Head: head, Why: "Base merged."}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	if b := wait(t, done); b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
}
