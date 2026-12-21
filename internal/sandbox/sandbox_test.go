package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/naming"
)

// fixture is a bare "origin", the operator's clone of it, and a root for
// worktrees outside the clone. Everything is real git.
type fixture struct {
	origin   string
	operator string
	root     string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base := t.TempDir()
	f := fixture{
		origin:   filepath.Join(base, "origin.git"),
		operator: filepath.Join(base, "operator"),
		root:     filepath.Join(base, "worktrees"),
	}
	git(t, base, "init", "-q", "--bare", "-b", "main", f.origin)
	git(t, base, "clone", "-q", f.origin, f.operator)
	setIdentity(t, f.operator)
	writeFile(t, f.operator, "README.md", "hello\n")
	git(t, f.operator, "add", "README.md")
	git(t, f.operator, "commit", "-q", "-m", "initial")
	git(t, f.operator, "push", "-q", "origin", "main")
	return f
}

func (f fixture) manager(t *testing.T) *Manager {
	t.Helper()
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.now = func() time.Time { return time.Unix(1795000000, 0) }
	return m
}

// mustBeAbs stops a test before it touches dir unless dir is absolute. An
// empty dir would mean the package directory, inside afm's own repo.
func mustBeAbs(t *testing.T, dir string) {
	t.Helper()
	if !filepath.IsAbs(dir) {
		t.Fatalf("refusing to use %q: not an absolute path", dir)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	mustBeAbs(t, dir)
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setIdentity(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	mustBeAbs(t, dir)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	mustBeAbs(t, dir)
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreateNamesTheBranchAfmsWayByDefault(t *testing.T) {
	sb, err := newFixture(t).manager(t).Create(context.Background(), "DEV-25", "Kernel: worktree sandbox")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := "afm/dev-25-kernel-worktree-sandbox"; sb.Branch != want {
		t.Errorf("branch = %q, want %q", sb.Branch, want)
	}
	if got := git(t, sb.Dir, "branch", "--show-current"); got != sb.Branch {
		t.Errorf("worktree is on %q, want %q", got, sb.Branch)
	}
}

// A pack's branch shape carries through every step that names the branch:
// the worktree, the push, a base merge, a failure's recovery ref and the
// branch's deletion once merged.
func TestThePacksBranchShapeCarriesThrough(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	shapes := naming.Shapes{Branch: "{type}/{KEY}-{slug}"}
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Branch: shapes.BranchName})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	const key, title = "XY-3931", "fix(unlock): Unlock keeps badge"
	sb, err := m.Create(ctx, key, title)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	const want = "fix/XY-3931-unlock-keeps-badge"
	if sb.Branch != want {
		t.Fatalf("branch = %q, want %q", sb.Branch, want)
	}
	if got := git(t, sb.Dir, "branch", "--show-current"); got != want {
		t.Errorf("worktree is on %q, want %q", got, want)
	}
	setIdentity(t, sb.Dir)
	writeFile(t, sb.Dir, "README.md", "built\n")
	git(t, sb.Dir, "commit", "-q", "-am", "fix(unlock): keep it (XY-3931)")
	git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
	if err := m.Ready(ctx, sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}

	f.moveBase(t, "other.txt", "x\n")
	if _, err := m.BaseHead(ctx); err != nil {
		t.Fatalf("BaseHead: %v", err)
	}
	again, err := m.Create(ctx, key, title)
	if err != nil || again.Branch != want {
		t.Fatalf("Create again = %q, %v; want %q", again.Branch, err, want)
	}
	if _, err := m.MergeBase(ctx, again); err != nil {
		t.Fatalf("MergeBase: %v", err)
	}
	if ref, err := m.Fail(ctx, again); err != nil || !strings.HasPrefix(ref, "refs/afm/recovery/xy-3931/") {
		t.Errorf("Fail = %q, %v; want a recovery ref for xy-3931", ref, err)
	}
	if err := m.Merged(ctx, again); err != nil {
		t.Fatalf("Merged: %v", err)
	}
	if out := git(t, f.operator, "branch", "--list", want); out != "" {
		t.Errorf("branch %s is still there after Merged: %q", want, out)
	}
}

func TestTwoTicketsAtOnceLeaveTheOperatorAlone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)

	// The operator is mid-work: a local edit and an untracked file.
	writeFile(t, f.operator, "README.md", "operator's edit\n")
	writeFile(t, f.operator, "notes.txt", "scratch\n")
	before := snapshotOf(t, f.operator)

	boxes := createAll(ctx, t, m, "DEV-1", "DEV-2")
	for _, sb := range boxes {
		if !strings.HasPrefix(sb.Dir, f.root) {
			t.Errorf("%s worktree %s is not under the root %s", sb.Key, sb.Dir, f.root)
		}
		if got := git(t, sb.Dir, "branch", "--show-current"); got != sb.Branch {
			t.Errorf("%s is on %q, want %q", sb.Key, got, sb.Branch)
		}
		if got := readFile(t, sb.Dir, "README.md"); got != "hello\n" {
			t.Errorf("%s README = %q, want the base branch's", sb.Key, got)
		}
		// Each ticket builds: change a file and commit in its own worktree.
		setIdentity(t, sb.Dir)
		writeFile(t, sb.Dir, "README.md", "built by "+sb.Key+"\n")
		git(t, sb.Dir, "commit", "-q", "-am", "work on "+sb.Key)
	}
	if boxes[0].Dir == boxes[1].Dir || boxes[0].Branch == boxes[1].Branch {
		t.Fatalf("tickets share a worktree or branch: %+v", boxes)
	}
	if got := readFile(t, boxes[0].Dir, "README.md"); got != "built by DEV-1\n" {
		t.Errorf("DEV-1's worktree saw DEV-2's change: %q", got)
	}

	if after := snapshotOf(t, f.operator); after != before {
		t.Errorf("operator's checkout changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

// checkout is what the operator would notice changing in their clone.
type checkout struct {
	head, branch, status, readme string
}

func snapshotOf(t *testing.T, dir string) checkout {
	t.Helper()
	return checkout{
		head:   git(t, dir, "rev-parse", "HEAD"),
		branch: git(t, dir, "branch", "--show-current"),
		status: git(t, dir, "status", "--porcelain"),
		readme: readFile(t, dir, "README.md"),
	}
}

// createAll creates a sandbox per key at the same time.
func createAll(ctx context.Context, t *testing.T, m *Manager, keys ...string) []Sandbox {
	t.Helper()
	boxes := make([]Sandbox, len(keys))
	errs := make([]error, len(keys))
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			boxes[i], errs[i] = m.Create(ctx, key, "ticket "+key)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Create %s: %v", keys[i], err)
		}
	}
	return boxes
}

func TestCreateStartsFromTheRemoteBase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)

	// Someone else pushes to main; the operator's local main is now stale.
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", "-q", f.origin, other)
	setIdentity(t, other)
	writeFile(t, other, "README.md", "newer\n")
	git(t, other, "commit", "-q", "-am", "newer")
	git(t, other, "push", "-q", "origin", "main")
	want := git(t, other, "rev-parse", "HEAD")

	sb, err := f.manager(t).Create(ctx, "DEV-3", "fresh")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := git(t, sb.Dir, "rev-parse", "HEAD"); got != want {
		t.Errorf("worktree starts at %s, want the remote's %s", got, want)
	}
}

func TestNewBranchHasNoUpstream(t *testing.T) {
	f := newFixture(t)
	sb, err := f.manager(t).Create(context.Background(), "DEV-9", "upstream")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// An upstream of origin/main would let a plain `git push` land on main.
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "--abbrev-ref", "@{upstream}")
	cmd.Dir = sb.Dir
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Errorf("branch %s tracks %s, want no upstream", sb.Branch, strings.TrimSpace(string(out)))
	}
}

func TestCreateAgainReturnsTheSameWorktree(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)

	first, err := m.Create(ctx, "DEV-4", "again")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	writeFile(t, first.Dir, "wip.txt", "keep me\n")

	second, err := m.Create(ctx, "DEV-4", "again")
	if err != nil {
		t.Fatalf("Create again: %v", err)
	}
	if first.Kept || !second.Kept {
		t.Errorf("Kept = %v then %v, want false for a new worktree then true for the kept one", first.Kept, second.Kept)
	}
	second.Kept = false
	if !reflect.DeepEqual(second, first) {
		t.Errorf("second Create = %+v, want %+v", second, first)
	}
	if got := readFile(t, second.Dir, "wip.txt"); got != "keep me\n" {
		t.Errorf("work in progress lost: %q", got)
	}
}

// A ticket QA sent back is built on a new branch from the base, beside its
// old merged branch; asked again it gets that worktree back, and a worktree
// still left on the old branch is refused rather than reused.
func TestCreateFreshMakesANewBranchFromTheBase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	old, err := m.Create(ctx, "DEV-6", "bounced")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	setIdentity(t, old.Dir)
	writeFile(t, old.Dir, "a.txt", "first go\n")
	git(t, old.Dir, "add", "a.txt")
	git(t, old.Dir, "commit", "-q", "-m", "first go")
	if _, err := m.CreateFresh(ctx, "DEV-6", "bounced", "-qa1"); err == nil {
		t.Error("CreateFresh reused a worktree left on the old branch")
	}
	if err := m.Ready(ctx, old); err != nil {
		t.Fatal(err)
	}

	sb, err := m.CreateFresh(ctx, "DEV-6", "bounced", "-qa1")
	if err != nil {
		t.Fatalf("CreateFresh: %v", err)
	}
	if sb.Branch != old.Branch+"-qa1" || sb.Kept {
		t.Errorf("CreateFresh = %+v, want a new worktree on %s-qa1", sb, old.Branch)
	}
	if got, want := git(t, sb.Dir, "rev-parse", "HEAD"), git(t, f.operator, "rev-parse", "origin/main"); got != want {
		t.Errorf("new branch starts at %s, want the base %s", got, want)
	}
	again, err := m.CreateFresh(ctx, "DEV-6", "bounced", "-qa1")
	if err != nil || !again.Kept || again.Branch != sb.Branch {
		t.Errorf("CreateFresh again = %+v, %v; want the kept worktree", again, err)
	}
}

func TestFailKeepsWorktreeAndRecoveryRef(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb, err := m.Create(ctx, "DEV-5", "fails")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	setIdentity(t, sb.Dir)
	writeFile(t, sb.Dir, "a.txt", "committed\n")
	git(t, sb.Dir, "add", "a.txt")
	git(t, sb.Dir, "commit", "-q", "-m", "partial work")
	writeFile(t, sb.Dir, "a.txt", "uncommitted edit\n")
	writeFile(t, sb.Dir, "new.txt", "untracked\n")
	statusBefore := git(t, sb.Dir, "status", "--porcelain")

	ref, err := m.Fail(ctx, sb)
	if err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if want := "refs/afm/recovery/dev-5/1795000000"; ref != want {
		t.Errorf("recovery ref = %q, want %q", ref, want)
	}
	if !exists(sb.Dir) {
		t.Fatal("Fail removed the worktree")
	}
	if got := git(t, sb.Dir, "status", "--porcelain"); got != statusBefore {
		t.Errorf("Fail changed the worktree:\nbefore %q\nafter  %q", statusBefore, got)
	}

	// The ref holds everything, committed or not, and sits on the work.
	if got := git(t, f.operator, "show", ref+":a.txt"); got != "uncommitted edit" {
		t.Errorf("recovery a.txt = %q, want the uncommitted edit", got)
	}
	if got := git(t, f.operator, "show", ref+":new.txt"); got != "untracked" {
		t.Errorf("recovery new.txt = %q, want the untracked file", got)
	}
	head := git(t, sb.Dir, "rev-parse", "HEAD")
	if got := git(t, f.operator, "rev-parse", ref+"^"); got != head {
		t.Errorf("recovery parent = %s, want the branch head %s", got, head)
	}
}

func TestFailOnACleanWorktreePointsAtHead(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb, err := m.Create(ctx, "DEV-6", "clean")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	ref, err := m.Fail(ctx, sb)
	if err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if got, want := git(t, f.operator, "rev-parse", ref), git(t, sb.Dir, "rev-parse", "HEAD"); got != want {
		t.Errorf("recovery ref = %s, want HEAD %s", got, want)
	}
}

func TestChangedSummarisesARecoveryRefAgainstTheBase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	m := f.manager(t)
	sb, err := m.Create(ctx, "DEV-7", "changes")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	setIdentity(t, sb.Dir)
	writeFile(t, sb.Dir, "a.txt", "committed\n")
	git(t, sb.Dir, "add", "a.txt")
	git(t, sb.Dir, "commit", "-q", "-m", "partial work")
	writeFile(t, sb.Dir, "new.txt", "untracked\n")
	ref, err := m.Fail(ctx, sb)
	if err != nil {
		t.Fatalf("Fail: %v", err)
	}
	got, err := m.Changed(ctx, sb, ref)
	if err != nil {
		t.Fatalf("Changed: %v", err)
	}
	for _, want := range []string{"a.txt", "new.txt", "2 files changed"} {
		if !strings.Contains(got, want) {
			t.Errorf("Changed = %q, want it to name %q", got, want)
		}
	}
	if _, err := m.Changed(ctx, sb, "refs/afm/recovery/none/1"); err == nil {
		t.Error("Changed on a missing ref returned no error")
	}
}

func TestMergedDeletesBranch(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, f fixture, sb Sandbox)
	}{
		{name: "remote branch already deleted", setup: func(t *testing.T, _ fixture, sb Sandbox) {
			git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
			git(t, sb.Dir, "push", "-q", "origin", "--delete", sb.Branch)
		}},
		{name: "remote branch still there", setup: func(t *testing.T, _ fixture, sb Sandbox) {
			git(t, sb.Dir, "push", "-q", "origin", sb.Branch)
		}},
		{name: "worktree folder already gone", setup: func(t *testing.T, _ fixture, sb Sandbox) {
			if err := os.RemoveAll(sb.Dir); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "worktree folder gone and pruned", setup: func(t *testing.T, f fixture, sb Sandbox) {
			if err := os.RemoveAll(sb.Dir); err != nil {
				t.Fatal(err)
			}
			git(t, f.operator, "worktree", "prune")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			sb := committedSandbox(t, f.manager(t), "DEV-7")
			tt.setup(t, f, sb)
			if err := f.manager(t).Merged(context.Background(), sb); err != nil {
				t.Fatalf("Merged: %v", err)
			}
			if exists(sb.Dir) || strings.Contains(git(t, f.operator, "worktree", "list"), sb.Dir) {
				t.Error("worktree still exists")
			}
			if git(t, f.operator, "branch", "--list", sb.Branch) != "" {
				t.Error("local branch kept, want it deleted")
			}
		})
	}
}

// committedSandbox creates a sandbox for key with one commit of work on it.
func committedSandbox(t *testing.T, m *Manager, key string) Sandbox {
	t.Helper()
	sb, err := m.Create(context.Background(), key, "done")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	setIdentity(t, sb.Dir)
	writeFile(t, sb.Dir, "b.txt", "work\n")
	git(t, sb.Dir, "add", "b.txt")
	git(t, sb.Dir, "commit", "-q", "-m", "work")
	return sb
}

func TestNewRefuses(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "not a repository", cfg: Config{Repo: t.TempDir(), Root: f.root, Base: "main", Remote: "origin"}},
		{name: "root inside the checkout", cfg: Config{Repo: f.operator, Root: filepath.Join(f.operator, ".afm"), Base: "main", Remote: "origin"}},
		{name: "root is the checkout", cfg: Config{Repo: f.operator, Root: f.operator, Base: "main", Remote: "origin"}},
		{name: "no base", cfg: Config{Repo: f.operator, Root: f.root, Remote: "origin"}},
		{name: "no remote", cfg: Config{Repo: f.operator, Root: f.root, Base: "main"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
}

func TestCreateRefusesBadKeys(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	for _, key := range []string{"", "../etc", "DEV-1/../x", "dev 1", "DEV-"} {
		t.Run(key, func(t *testing.T) {
			if _, err := m.Create(context.Background(), key, "x"); err == nil {
				t.Errorf("Create(%q) succeeded, want an error", key)
			}
		})
	}
}

func TestCreateFailsWhenTheRemoteIsGone(t *testing.T) {
	f := newFixture(t)
	if err := os.RemoveAll(f.origin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager(t).Create(context.Background(), "DEV-8", "x"); err == nil {
		t.Error("Create with no remote succeeded, want an error")
	}
}
