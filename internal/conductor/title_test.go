package conductor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// BranchChange reads the change head makes on base from the bare remote,
// as GitHub's comparison would.
func (f *fakePRs) BranchChange(_ context.Context, base, head string) (commits, files []string, err error) {
	lines := func(args ...string) []string {
		out, err := gitOut(context.Background(), f.remote, args...)
		if err != nil || out == "" {
			return nil
		}
		return strings.Split(out, "\n")
	}
	return lines("log", "--no-merges", "--reverse", "--format=%s", base+".."+head),
		lines("diff", "--name-only", base+"..."+head), nil
}

// EditTitle records the title fake GitHub was asked to set.
func (f *fakePRs) EditTitle(_ context.Context, n int, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.titled == nil {
		f.titled = map[int]string{}
	}
	f.titled[n] = title
	return nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output() //nolint:gosec // a test fake
	return strings.TrimSpace(string(out)), err
}

// titleShapes are a repo's naming shapes whose pull request title names
// the scope of its change before the key.
var titleShapes = naming.Shapes{Title: "{type}({scope}): {KEY} {summary}", Commit: "{type}({scope}): {summary} ({KEY})"}

// titledRun is f's run with the repo's title and commit shapes, as the
// server gives a run its workers.
func titledRun(f fixture) *RunWorkers {
	return f.desk.ForRun(Run{
		ID: f.run.ID, Repo: "acme/web", Remote: f.remote, Base: "main",
		Branch: func(t tracker.Ticket) string { return "afm/" + strings.ToLower(t.Key) },
		Brief:  func(t tracker.Ticket) string { return "Build " + t.Key + "." },
		Title: func(t tracker.Ticket, ch naming.Change) (string, error) {
			return titleShapes.PRTitleFor(t.Key, t.Title, ch)
		},
		TitleFits: func(t tracker.Ticket, title string) bool {
			return titleShapes.TitleMatches(t.Key, title) && title != titleShapes.PRTitle(t.Key, t.Title)
		},
		CommitTemplate: titleShapes.Commit,
	})
}

// pushChange pushes one commit with subject, adding file, on branch of
// remote, and returns its head.
func pushChange(t *testing.T, remote, branch, subject, file string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(dir), "clone", "-q", remote, dir)
	git(t, dir, "checkout", "-q", "-b", branch)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", file)
	git(t, dir, "commit", "-q", "-m", subject)
	git(t, dir, "push", "-q", "origin", branch)
	return git(t, dir, "rev-parse", "HEAD")
}

// a pull request a worker's build opens is titled from its
// change, the pushed branch's commits and files, as the conductor titles
// its own, and its grant carries the repo's commit template.
func TestAWorkersPullRequestIsTitledFromItsChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	rw := titledRun(f)
	done := make(chan built, 1)
	go func() {
		pr, err := rw.Build(ctx, "ann", ticket)
		done <- built{pr, err}
	}()
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if g.CommitTemplate != titleShapes.Commit {
		t.Errorf("grant's commit template = %q; want the repo's %q", g.CommitTemplate, titleShapes.Commit)
	}
	head := pushChange(t, f.remote, g.Plan.Branch, "feat(orbit): look up the parcel (DEV-7)", "orbit/lookup.go")
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: g.Plan.Branch, Head: head, Why: "Built."}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	if b := wait(t, done); b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
	f.prs.mu.Lock()
	defer f.prs.mu.Unlock()
	if len(f.prs.opened) != 1 {
		t.Fatalf("opened %d pull requests; want 1", len(f.prs.opened))
	}
	if got, want := f.prs.opened[0].Title, "feat(orbit): DEV-7 Show the widgets"; got != want {
		t.Errorf("title = %q; want %q, read from the change under orbit/", got, want)
	}
}

// a pull request kept from earlier work whose title is out of the
// shape, or is the one afm gave it without reading its change, is
// retitled from its change; one a person titled in the shape is kept.
func TestAKeptPullRequestIsRetitledFromItsChange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, title, want string
	}{
		{"out of the shape", "DEV-7: Show the widgets", "feat(orbit): DEV-7 Show the widgets"},
		{"titled without its change", "feat(dev): DEV-7 Show the widgets", "feat(orbit): DEV-7 Show the widgets"},
		{"titled by a person in the shape", "fix(api): DEV-7 Show the widgets", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, online("ann", 1))
			f.prs.pulls = map[int]github.Pull{12: {Number: 12, State: github.Open, Title: c.title, URL: "https://github.com/acme/web/pull/12"}}
			rw := titledRun(f)
			const branch = "afm/dev-7-show-the-widgets"
			o := scheduler.WorkOrder{Earlier: &scheduler.Earlier{Branch: branch, PR: 12}}
			done := make(chan built, 1)
			go func() {
				pr, err := rw.BuildOrdered(ctx, "ann", ticket, o)
				done <- built{pr, err}
			}()
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
			head := pushChange(t, f.remote, branch, "feat(orbit): look up the parcel (DEV-7)", "orbit/lookup.go")
			if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
				Branch: branch, Head: head, Why: "Built."}); err != nil {
				t.Fatalf("Result: %v", err)
			}
			if b := wait(t, done); b.err != nil || b.pr.Number != 12 {
				t.Fatalf("Build = %+v, %v; want pull request 12 kept", b.pr, b.err)
			}
			f.prs.mu.Lock()
			defer f.prs.mu.Unlock()
			if got := f.prs.titled[12]; got != c.want {
				t.Errorf("retitled to %q; want %q", got, c.want)
			}
		})
	}
}
