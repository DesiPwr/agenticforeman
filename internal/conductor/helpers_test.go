package conductor

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// fakePRs is fake GitHub: it records each pull request opened.
type fakePRs struct {
	mu     sync.Mutex
	opened []github.NewPR
	pulls  map[int]github.Pull  // the open pull requests it can read, by number
	remote string               // the bare repo standing in for GitHub's copy
	titled map[int]string       // the titles it was asked to set, by number
	open   map[string]github.PR // the pull requests open before the build, by head branch
}

func (f *fakePRs) Create(_ context.Context, p github.NewPR) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.open[p.Head]; ok {
		return github.PR{}, fmt.Errorf("gh pr create: exit status 1: a pull request for branch %q already exists", p.Head)
	}
	f.opened = append(f.opened, p)
	n := 40 + len(f.opened)
	return github.PR{Number: n, URL: "https://github.com/acme/web/pull/" + strconv.Itoa(n)}, nil
}

func (f *fakePRs) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opened)
}

// fixture is a conductor's store with one run and its desk, a bare git
// remote with a main branch, and fake GitHub.
type fixture struct {
	st     *store.Store
	desk   *Desk
	run    store.Run
	rw     *RunWorkers
	prs    *fakePRs
	remote string
}

var ticket = tracker.Ticket{Key: "DEV-7", Title: "Show the widgets", Description: "## Acceptance criteria\n\n* It lists them\n"}

func newFixture(t *testing.T, machines ...store.Machine) fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range machines {
		if _, err := st.CreateMachine(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	remote := bareRemote(t)
	prs := &fakePRs{remote: remote}
	desk := New(st, Config{GitHub: func(string) (PROpener, error) { return prs, nil }, Eligible: []Eligibility{RepoAllowed},
		Poll: 10 * time.Millisecond})
	rw := desk.ForRun(Run{
		ID: run.ID, Repo: "acme/web", Remote: remote, Base: "main",
		Branch: func(t tracker.Ticket) string { return "afm/" + strings.ToLower(t.Key) },
		Brief:  func(t tracker.Ticket) string { return "Build " + t.Key + "." },
		Checks: []workerproto.CheckSpec{{Name: "make test", Command: "make test"}},
		Gate:   workerproto.GateSpec{MaxRounds: 2, CheckTimeout: time.Minute},
	})
	return fixture{st: st, desk: desk, run: run, rw: rw, prs: prs, remote: remote}
}

// online is a worker machine approved for acme/web and online.
func online(name string, slots int) store.Machine {
	return store.Machine{Name: name, Owner: name, State: store.MachineOnline, SlotsOffered: slots, SlotsAllowed: slots,
		ReposOffered: []string{"acme/web"}, ReposAllowed: []string{"acme/web"}}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// bareRemote is a bare repo with one commit on main.
func bareRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote.git")
	git(t, dir, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(dir, "seed")
	git(t, dir, "clone", "-q", remote, seed)
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, seed, "push", "-q", "origin", "HEAD:main")
	return remote
}

// pushBranch clones remote, commits on DEV-7's branch and pushes it, as a
// worker's builder turn does, returning the head it pushed.
func pushBranch(t *testing.T, remote string) string {
	t.Helper()
	const branch = "afm/dev-7"
	dir := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(dir), "clone", "-q", remote, dir)
	git(t, dir, "checkout", "-q", "-b", branch)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "build "+branch)
	git(t, dir, "push", "-q", "origin", branch)
	return git(t, dir, "rev-parse", "HEAD")
}

// ask asks for work as machine until it is granted some, or fails.
func ask(t *testing.T, d *Desk, req workerproto.WorkRequest) *workerproto.WorkGrant {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		g, err := d.Work(context.Background(), req.Machine, &req)
		if err != nil {
			t.Fatalf("Work(%s): %v", req.Machine, err)
		}
		if g != nil {
			return g
		}
	}
	t.Fatalf("%s was granted no work", req.Machine)
	return nil
}

type built struct {
	pr  github.PR
	err error
}

// build starts Build in the background and returns where it ends.
func (f fixture) build(machine string) <-chan built {
	out := make(chan built, 1)
	go func() {
		pr, err := f.rw.Build(context.Background(), machine, ticket)
		out <- built{pr, err}
	}()
	return out
}

func wait(t *testing.T, c <-chan built) built {
	t.Helper()
	select {
	case b := <-c:
		return b
	case <-time.After(10 * time.Second):
		t.Fatal("Build did not end")
		return built{}
	}
}

// kinds are the run's event kinds about the ticket, in order.
func (f fixture) kinds(t *testing.T) []string {
	t.Helper()
	evs, err := f.st.ListEvents(context.Background(), f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}
