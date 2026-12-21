package reference

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, repo, rel, text string) string {
	t.Helper()
	path := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", rel)
	runGit(t, repo, "commit", "-q", "-m", "update "+rel)
	return runGit(t, repo, "rev-parse", "HEAD")
}

// writableAfter gives dir's directories their write bits back once the test
// ends, so the read-only copies in it can be removed.
func writableAfter(t *testing.T, dir string) string {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})
	return dir
}

func TestNamedFindsRepoAndRef(t *testing.T) {
	tests := []struct {
		name, text string
		want       []Mention
	}{
		{"at a commit", "call reasons from the prototypes repo (Globex-Corp/prototypes at ff0a78ee).",
			[]Mention{{Repo: "Globex-Corp/prototypes", Ref: "ff0a78ee"}}},
		{"with an at sign", "see `acme/web@v1.2.0` for the old flow", []Mention{{Repo: "acme/web", Ref: "v1.2.0"}}},
		{"each once", "acme/web@abc1234 and again acme/web@abc1234", []Mention{{Repo: "acme/web", Ref: "abc1234"}}},
		{"a path is not a repo", "internal/hub at the top of the file", nil},
		{"at a word", "acme/web at least once", nil},
		{"no ref", "acme/web holds it", nil},
		{"a go module is not a repo", "bump modernc.org/sqlite@v1.59.0 and golang.org/x/tools@v0.1.0", nil},
		{"at the start of a line", "acme/web@abc1234", []Mention{{Repo: "acme/web", Ref: "abc1234"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Named(tt.text); !slices.Equal(got, tt.want) {
				t.Errorf("Named = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestForTakesTheTicketsRefThenThePinnedOne(t *testing.T) {
	listed := []Repo{
		{Repo: "acme/proto", Path: "/src/proto", Ref: "main"},
		{Repo: "acme/docs", Path: "/src/docs", Ref: "v2"},
		{Repo: "acme/plain", Path: "/src/plain"},
	}
	text := "Build from ACME/proto at ff0a78ee, and take the copy from other/repo at 1234abcd."
	wants, unlisted := For(text, listed)
	want := []Want{
		{Repo: listed[0], Ref: "ff0a78ee", Named: true},
		{Repo: listed[1], Ref: "v2"},
		{Repo: listed[2], Ref: "HEAD"},
	}
	if !slices.Equal(wants, want) {
		t.Errorf("wants = %+v, want %+v", wants, want)
	}
	if !slices.Equal(unlisted, []Mention{{Repo: "other/repo", Ref: "1234abcd"}}) {
		t.Errorf("unlisted = %+v", unlisted)
	}
}

func TestCheckoutIsReadOnlyAtTheNamedRef(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	first := commit(t, src, "calls/reasons.md", "v1 reasons\n")
	commit(t, src, "calls/reasons.md", "v2 reasons\n")
	root := writableAfter(t, t.TempDir())

	c, err := Checkout(ctx, root, Want{Repo: Repo{Repo: "acme/proto", Path: src}, Ref: first[:8], Named: true})
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if c.Commit != first || !strings.HasPrefix(c.Dir, root) {
		t.Errorf("checkout = %+v, want commit %s under %s", c, first, root)
	}
	file := filepath.Join(c.Dir, "calls", "reasons.md")
	text, err := os.ReadFile(file)
	if err != nil || string(text) != "v1 reasons\n" {
		t.Fatalf("read = %q, %v; want the named ref's text", text, err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Errorf("file mode = %v, %v; want no write bits", info.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(c.Dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("checkout has a .git (%v): it could be committed or pushed", err)
	}
	again, err := Checkout(ctx, root, Want{Repo: Repo{Repo: "acme/proto", Path: src}, Ref: first})
	if err != nil || again.Dir != c.Dir {
		t.Errorf("second checkout = %+v, %v; want the same dir %s", again, err, c.Dir)
	}
}

func TestCheckoutOfAnUnknownRefFails(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	commit(t, src, "a.md", "a\n")
	_, err := Checkout(context.Background(), t.TempDir(), Want{Repo: Repo{Repo: "acme/proto", Path: src}, Ref: "deadbeef"})
	if err == nil || !strings.Contains(err.Error(), "acme/proto") || !strings.Contains(err.Error(), "deadbeef") {
		t.Errorf("err = %v, want one naming the repo and ref", err)
	}
}

func TestBriefStatesEachPathAndThatItIsReadOnly(t *testing.T) {
	if Brief(nil) != "" {
		t.Error("no checkouts should add nothing")
	}
	b := Brief([]Checked{{Repo: "acme/proto", Ref: "ff0a78ee", Commit: "ff0a78ee11", Dir: "/r/acme/proto/ff0a78ee11"}})
	for _, want := range []string{"acme/proto", "ff0a78ee", "/r/acme/proto/ff0a78ee11", "read-only", "never"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief does not say %q:\n%s", want, b)
		}
	}
}

func TestForMatchesAListedRepoByItsShortName(t *testing.T) {
	proto := Repo{Repo: "Globex-Corp/prototypes", Path: "/src/proto"}
	tests := []struct {
		name, text string
		listed     []Repo
		ref        string
	}{
		{"a sentence naming a commit", "the reasons in the design at prototypes commit ff0a78ee", []Repo{proto}, "ff0a78ee"},
		{"the repo at", "read the prototypes repo at ff0a78ee first", []Repo{proto}, "ff0a78ee"},
		{"no trailing s", "as in prototype ff0a78ee", []Repo{proto}, "ff0a78ee"},
		{"any case", "Prototypes Commit ff0a78ee", []Repo{proto}, "ff0a78ee"},
		{"a full hash", "prototypes commit ff0a78ee11223344556677889900aabbccddeeff", []Repo{proto},
			"ff0a78ee11223344556677889900aabbccddeeff"},
		{"a listed name that ends in s", "see design commit abc1234", []Repo{{Repo: "acme/designs", Path: "/d"}}, "abc1234"},
		{"at a word", "prototypes at the top", []Repo{proto}, "HEAD"},
		{"too far", "prototypes are what the team built long ago at ff0a78ee", []Repo{proto}, "HEAD"},
		{"part of another repo's name", "other/prototypes at ff0a78ee", []Repo{proto}, "HEAD"},
		{"part of a longer word", "myprototypes commit ff0a78ee", []Repo{proto}, "HEAD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wants, _ := For(tt.text, tt.listed)
			if len(wants) != 1 || wants[0].Ref != tt.ref || wants[0].Named != (tt.ref != "HEAD") {
				t.Errorf("wants = %+v, want ref %s", wants, tt.ref)
			}
		})
	}
}

func TestForNamesNoUnlistedRepoByShortName(t *testing.T) {
	wants, unlisted := For("the designs repo at ff0a78ee", []Repo{{Repo: "acme/proto", Path: "/p"}})
	if len(unlisted) != 0 || wants[0].Ref != "HEAD" || wants[0].Named {
		t.Errorf("wants = %+v, unlisted = %+v; want nothing named", wants, unlisted)
	}
}

func TestForPrefersTheFullName(t *testing.T) {
	wants, _ := For("prototypes commit 1111111, built from acme/prototypes at 2222222", []Repo{{Repo: "acme/prototypes", Path: "/p"}})
	if wants[0].Ref != "2222222" {
		t.Errorf("wants = %+v, want the full name's ref", wants)
	}
}

func TestAShortNamedCommitIsCopiedAndAnUnknownOneReported(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	first := commit(t, src, "calls/reasons.md", "v1 reasons\n")
	commit(t, src, "calls/reasons.md", "v2 reasons\n")
	root := writableAfter(t, t.TempDir())
	listed := []Repo{{Repo: "acme/prototypes", Path: src}}

	wants, _ := For("the reasons in the design at prototypes commit "+first[:8], listed)
	c, err := Checkout(ctx, root, wants[0])
	if err != nil || c.Commit != first {
		t.Fatalf("checkout = %+v, %v; want commit %s", c, err, first)
	}
	if !strings.Contains(Brief([]Checked{c}), first) {
		t.Errorf("brief does not give the copy's commit %s", first)
	}

	wants, _ = For("the reasons in the design at prototypes commit 0bad0bad", listed)
	if _, err := Checkout(ctx, root, wants[0]); err == nil || !strings.Contains(err.Error(), "0bad0bad") {
		t.Errorf("err = %v, want the unknown commit reported, not the clone's HEAD", err)
	}
}

// remoteClone is a clone of a bare remote holding one commit of a.md, and
// a second clone of it a test merges into the remote from, as GitHub takes
// a merge the operator's clone has not fetched.
func remoteClone(t *testing.T) (clone, merger string) {
	t.Helper()
	remote, seed := t.TempDir(), t.TempDir()
	runGit(t, remote, "init", "-q", "--bare", "-b", "main")
	runGit(t, seed, "init", "-q", "-b", "main")
	commit(t, seed, "a.md", "before\n")
	runGit(t, seed, "push", "-q", remote, "main")
	clone, merger = t.TempDir(), t.TempDir()
	runGit(t, clone, "clone", "-q", remote, ".")
	runGit(t, merger, "clone", "-q", remote, ".")
	return clone, merger
}

// QA read a repo from a clone that had not fetched
// a recent merge. A copy at the clone's HEAD or at a branch is the
// remote's base branch as it is now, not the clone's stale one.
func TestCheckoutOfABranchFetchesItsMergesFromTheRemote(t *testing.T) {
	for _, ref := range []string{"HEAD", "main"} {
		t.Run(ref, func(t *testing.T) {
			ctx := context.Background()
			clone, merger := remoteClone(t)
			merged := commit(t, merger, "a.md", "after\n")
			runGit(t, merger, "push", "-q", "origin", "main")
			root := writableAfter(t, t.TempDir())

			c, err := Checkout(ctx, root, Want{Repo: Repo{Repo: "acme/orbit", Path: clone}, Ref: ref})
			if err != nil {
				t.Fatalf("Checkout: %v", err)
			}
			if c.Commit != merged {
				t.Errorf("commit = %s, want the remote's merge %s", c.Commit, merged)
			}
			text, err := os.ReadFile(filepath.Join(c.Dir, "a.md"))
			if err != nil || string(text) != "after\n" {
				t.Errorf("a.md = %q, %v; want the merged text", text, err)
			}
		})
	}
}

// A ticket pinned a repo at an abbreviated
// commit merged after the clone last fetched. A remote serves only full
// object names or refs, so the commit comes in with the remote's branches.
func TestCheckoutOfAnAbbreviatedCommitOnlyOnTheRemoteCopiesIt(t *testing.T) {
	ctx := context.Background()
	clone, merger := remoteClone(t)
	merged := commit(t, merger, "a.md", "after\n")
	runGit(t, merger, "push", "-q", "origin", "main")
	root := writableAfter(t, t.TempDir())
	repo := Repo{Repo: "acme/shared", Path: clone}

	c, err := Checkout(ctx, root, Want{Repo: repo, Ref: merged[:10], Named: true})
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if c.Commit != merged {
		t.Errorf("commit = %s, want the remote's %s", c.Commit, merged)
	}
	text, err := os.ReadFile(filepath.Join(c.Dir, "a.md"))
	if err != nil || string(text) != "after\n" {
		t.Errorf("a.md = %q, %v; want the merged text", text, err)
	}

	_, err = Checkout(ctx, root, Want{Repo: repo, Ref: "0bad0bad0b", Named: true})
	if err == nil || !strings.Contains(err.Error(), "0bad0bad0b") || !strings.Contains(err.Error(), "acme/shared") {
		t.Errorf("err = %v, want the missing revision reported", err)
	}
}

// A clone whose remote cannot be read gives no copy, rather than a stale
// one taken for the remote's.
func TestCheckoutOfABranchFailsWhenTheRemoteCannotBeRead(t *testing.T) {
	clone, _ := remoteClone(t)
	runGit(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	_, err := Checkout(context.Background(), writableAfter(t, t.TempDir()), Want{Repo: Repo{Repo: "acme/orbit", Path: clone}, Ref: "HEAD"})
	if err == nil || !strings.Contains(err.Error(), "acme/orbit") {
		t.Errorf("err = %v, want the unreadable remote reported", err)
	}
}

// branchClone is a single-branch clone of a bare remote whose main holds
// a.md "main", and a commit of a.md "design" pushed afterwards to a second
// branch, design, only: the 14 Dec case, where a ticket pinned a design
// commit that is on no branch the clone fetches.
func branchClone(t *testing.T) (clone, design string) {
	t.Helper()
	remote, seed := t.TempDir(), t.TempDir()
	runGit(t, remote, "init", "-q", "--bare", "-b", "main")
	runGit(t, seed, "init", "-q", "-b", "main")
	commit(t, seed, "a.md", "main\n")
	runGit(t, seed, "push", "-q", remote, "main")
	clone = t.TempDir()
	runGit(t, clone, "clone", "-q", "--single-branch", "--branch", "main", remote, ".")
	runGit(t, seed, "checkout", "-q", "-b", "design")
	design = commit(t, seed, "a.md", "design\n")
	runGit(t, seed, "push", "-q", remote, "design")
	return clone, design
}

func TestCheckoutOfACommitOnlyOnASecondBranchCopiesIt(t *testing.T) {
	for _, n := range []int{40, 10} {
		t.Run(fmt.Sprintf("%d characters", n), func(t *testing.T) {
			clone, design := branchClone(t)
			root := writableAfter(t, t.TempDir())
			wants, _ := For("the login screen at acme/prototypes at "+design[:n], []Repo{{Repo: "acme/prototypes", Path: clone}})
			c, err := Checkout(context.Background(), root, wants[0])
			if err != nil {
				t.Fatalf("Checkout: %v", err)
			}
			if c.Commit != design {
				t.Errorf("commit = %s, want the second branch's %s", c.Commit, design)
			}
			text, err := os.ReadFile(filepath.Join(c.Dir, "a.md"))
			if err != nil || string(text) != "design\n" {
				t.Errorf("a.md = %q, %v; want the named commit's text", text, err)
			}
		})
	}
}

func TestCheckoutOfANamedSecondBranchIsAtItsTip(t *testing.T) {
	clone, design := branchClone(t)
	root := writableAfter(t, t.TempDir())
	wants, _ := For("read acme/prototypes@design", []Repo{{Repo: "acme/prototypes", Path: clone}})
	c, err := Checkout(context.Background(), root, wants[0])
	if err != nil || c.Commit != design {
		t.Fatalf("checkout = %+v, %v; want the design branch's tip %s", c, err, design)
	}
}

func TestCheckoutOfNoNamedRefIsTheDefaultBranch(t *testing.T) {
	clone, _ := branchClone(t)
	main := runGit(t, clone, "rev-parse", "HEAD")
	root := writableAfter(t, t.TempDir())
	wants, _ := For("no ref named here", []Repo{{Repo: "acme/prototypes", Path: clone}})
	c, err := Checkout(context.Background(), root, wants[0])
	if err != nil || c.Commit != main {
		t.Fatalf("checkout = %+v, %v; want the default branch's %s", c, err, main)
	}
}

func TestCheckoutOfACommitOnNoBranchNamesTheBranchesTried(t *testing.T) {
	clone, _ := branchClone(t)
	_, err := Checkout(context.Background(), writableAfter(t, t.TempDir()),
		Want{Repo: Repo{Repo: "acme/prototypes", Path: clone}, Ref: "0bad0bad0b", Named: true})
	if err == nil {
		t.Fatal("Checkout of a missing commit succeeded")
	}
	for _, want := range []string{"acme/prototypes", "0bad0bad0b", "main", "design", "could not be fetched"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to say %q", err, want)
		}
	}
}
