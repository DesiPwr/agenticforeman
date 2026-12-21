package review

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repoWith makes a repository with one commit, in the given object format.
func repoWith(t *testing.T, format string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main", "--object-format="+format)
	writeFile(t, dir, "main.go", "package main\n")
	commitAll(t, dir, "init")
	return dir
}

// qaRuns snapshots dir, lets qa change it, and returns what qaChanges reports.
func qaRuns(t *testing.T, dir string, qa func()) []string {
	t.Helper()
	ctx := context.Background()
	before, err := takeSnapshot(ctx, dir)
	if err != nil {
		t.Fatalf("takeSnapshot: %v", err)
	}
	qa()
	changed, err := qaChanges(ctx, dir, before)
	if err != nil {
		t.Fatalf("qaChanges: %v", err)
	}
	return changed
}

// A symlink the builder left is kept by its target, so QA pointing it
// elsewhere or deleting it is caught and the builder's link put back.
func TestQAChangingTheBuildersSymlinkIsCaughtAndUndone(t *testing.T) {
	retarget := func(t *testing.T, link string) {
		removeLink(t, link)
		symlink(t, "other.go", link)
	}
	for name, tt := range map[string]struct {
		staged bool
		qa     func(t *testing.T, link string)
	}{
		"points an untracked link elsewhere": {qa: retarget},
		"points a staged link elsewhere":     {staged: true, qa: retarget},
		"deletes an untracked link":          {qa: removeLink},
		"deletes a staged link":              {staged: true, qa: removeLink},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repoWith(t, "sha1")
			link := filepath.Join(dir, "link")
			symlink(t, "main.go", link)
			if tt.staged {
				gitIn(t, dir, "add", "link")
			}
			want := gitState(t, dir)
			changed := qaRuns(t, dir, func() { tt.qa(t, link) })
			if !slices.Equal(changed, []string{"link"}) {
				t.Errorf("changed = %q, want the link", changed)
			}
			if got, err := os.Readlink(link); err != nil || got != "main.go" {
				t.Errorf("link -> %q, %v; want the builder's main.go", got, err)
			}
			if got := gitState(t, dir); got != want {
				t.Errorf("after the undo:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func removeLink(t *testing.T, link string) {
	t.Helper()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
}

// Paths go to git on stdin, so an untracked set larger than the argument
// limit (1 MiB on macOS, 2 MiB on most Linux) is snapshotted and undone.
func TestQAWithALargeUntrackedSet(t *testing.T) {
	dir := repoWith(t, "sha1")
	long := filepath.Join(strings.Repeat("d", 200), strings.Repeat("e", 200))
	const files = 12000 // about 5 MB of path names
	for n := range files {
		writeFile(t, dir, filepath.Join(long, fmt.Sprintf("%s%05d", strings.Repeat("f", 100), n)), "keep")
	}
	// Odd names that a line-per-path protocol must quote.
	odd := []string{"new\nline.txt", "\"quoted\".txt", "back\\slash.txt", "tab\there.txt"}
	for _, p := range odd {
		writeFile(t, dir, p, "builder's")
	}
	changed := qaRuns(t, dir, func() {
		for _, p := range odd {
			writeFile(t, dir, p, "qa's")
		}
	})
	if !slices.Equal(changed, slices.Sorted(slices.Values(odd))) {
		t.Errorf("changed = %q, want %q", changed, odd)
	}
	for _, p := range odd {
		if b, err := os.ReadFile(filepath.Join(dir, p)); err != nil || string(b) != "builder's" {
			t.Errorf("%q = %q, %v; want the builder's", p, b, err)
		}
	}
}

// The empty entry that clears QA's index entries has the repository's hash
// length, so a SHA-256 repository is undone too.
func TestQAInASHA256Repository(t *testing.T) {
	dir := repoWith(t, "sha256")
	builderLeavesWork(t, dir)
	want := gitState(t, dir)
	changed := qaRuns(t, dir, func() {
		writeFile(t, dir, "staged.go", "package qa\n")
		gitIn(t, dir, "add", "staged.go")
		writeFile(t, dir, "main.go", "package qa\n")
	})
	if !slices.Equal(changed, []string{"main.go", "staged.go"}) {
		t.Errorf("changed = %q, want main.go and staged.go", changed)
	}
	if got := gitState(t, dir); got != want {
		t.Errorf("after the undo:\n%s\nwant:\n%s", got, want)
	}
	assertBuildersWork(t, dir)
}

// A worktree that was on a detached HEAD before QA goes back to that commit,
// still detached, whatever QA checked out or committed.
func TestQAFromADetachedHeadIsReturnedToIt(t *testing.T) {
	for name, checkout := range map[string][]string{
		"commits on the detached HEAD": nil,
		"checks out a branch":          {"checkout", "-q", "main"},
		"makes a branch":               {"checkout", "-q", "-b", "qa"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repoWith(t, "sha1")
			writeFile(t, dir, "second.go", "package main\n")
			commitAll(t, dir, "second")
			gitIn(t, dir, "checkout", "-q", "--detach", "HEAD~1")
			writeFile(t, dir, "builder.txt", "keep")
			head := gitIn(t, dir, "rev-parse", "HEAD")
			status := gitIn(t, dir, "status", "--porcelain")
			mainBefore := gitIn(t, dir, "rev-parse", "main")
			changed := qaRuns(t, dir, func() {
				if checkout != nil {
					gitIn(t, dir, checkout...)
				}
				writeFile(t, dir, "qa.go", "package qa\n")
				commitAll(t, dir, "qa")
			})
			if len(changed) == 0 {
				t.Fatal("QA's commit was not reported")
			}
			if got := gitIn(t, dir, "rev-parse", "--symbolic-full-name", "HEAD"); got != "HEAD\n" {
				t.Errorf("HEAD is on %q, want it detached", got)
			}
			assertUndone(t, dir, head, status)
			// QA committed on main only when it checked main out.
			if got := gitIn(t, dir, "rev-parse", "main"); (got == mainBefore) == slices.Equal(checkout, []string{"checkout", "-q", "main"}) {
				t.Errorf("main is at %s, was %s before QA", got, mainBefore)
			}
		})
	}
}
