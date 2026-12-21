package checkoutput

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

// repo is a real git repo whose main has a README and a log a check
// appends to, checked out on branch afm/dev-2.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
	write(t, dir, "README.md", "base\n")
	write(t, dir, "tracked.log", "base log\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	git(t, dir, "checkout", "-q", "-b", "afm/dev-2")
	return dir
}

// check runs fn as a check would, around Around, and returns what it wrote.
func check(t *testing.T, dir string, fn func()) []File {
	t.Helper()
	files, err := Around(context.Background(), dir, fn)
	if err != nil {
		t.Fatalf("Around: %v", err)
	}
	return files
}

func paths(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	slices.Sort(out)
	return out
}

func TestAroundNamesWhatTheCheckCreatedOrChangedAndNotTheBuildersWork(t *testing.T) {
	dir := repo(t)
	// The builder's own work before the check: an edit and a new file.
	write(t, dir, "README.md", "builder\n")
	write(t, dir, "mine.go", "package mine\n")
	files := check(t, dir, func() {
		write(t, dir, "tests/.logs/api.log", "service log\n")
		write(t, dir, "tracked.log", "base log\nmore\n")
		write(t, dir, "README.md", "builder\nformatted\n")
	})
	if got := paths(files); !slices.Equal(got, []string{"README.md", "tests/.logs/api.log", "tracked.log"}) {
		t.Fatalf("Around = %v", got)
	}
	for _, f := range files {
		if f.After == "" {
			t.Errorf("%s has no after state", f.Path)
		}
		if f.Path == "tests/.logs/api.log" && f.Before != "" {
			t.Errorf("a new file has a before state %q", f.Before)
		}
	}
}

func TestACheckThatWritesNothingNamesNothing(t *testing.T) {
	dir := repo(t)
	write(t, dir, "mine.go", "package mine\n")
	if files := check(t, dir, func() {}); len(files) != 0 {
		t.Errorf("Around = %v, want none", files)
	}
}

func TestPresentAndRestorePutBackWhatTheCheckWroteAndKeepTheBuildersFiles(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	write(t, dir, "README.md", "builder\n")
	files := check(t, dir, func() {
		write(t, dir, "tests/.logs/api.log", "service log\n")
		write(t, dir, "README.md", "builder\nformatted\n")
		write(t, dir, "tracked.log", "base log\nmore\n")
	})
	// The builder wrote over the README after the check, so it is its own
	// again; it also staged the log, as `git add -A` would.
	write(t, dir, "README.md", "builder again\n")
	write(t, dir, "mine.go", "package mine\n")
	git(t, dir, "add", "-A")
	found, err := Present(ctx, dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(found); !slices.Equal(got, []string{"tests/.logs/api.log", "tracked.log"}) {
		t.Fatalf("Present = %v", got)
	}
	if err := Restore(ctx, dir, found); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := read(t, dir, "tests/.logs/api.log"); ok {
		t.Error("the new log is still there")
	}
	if got, _ := read(t, dir, "tracked.log"); got != "base log\n" {
		t.Errorf("tracked.log = %q, want it as before the check", got)
	}
	if got, _ := read(t, dir, "README.md"); got != "builder again\n" {
		t.Errorf("README.md = %q, want the builder's", got)
	}
	if staged := git(t, dir, "diff", "--cached", "--name-only"); staged != "README.md\nmine.go" {
		t.Errorf("staged = %q, want only the builder's files", staged)
	}
	git(t, dir, "commit", "-q", "-m", "feat: mine")
	if tree := git(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(tree, ".logs") {
		t.Errorf("the commit carries the log: %s", tree)
	}
	if again, _ := Present(ctx, dir, files); len(again) != 0 {
		t.Errorf("Present after Restore = %v", paths(again))
	}
}

func TestDropTakesCommittedCheckOutputOffTheBranchAndKeepsTheBuildersFiles(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	files := check(t, dir, func() {
		write(t, dir, "tests/.logs/api.log", "service log\n")
		write(t, dir, "tracked.log", "base log\nmore\n")
	})
	write(t, dir, "mine.go", "package mine\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "feat: mine and logs (DEV-2)")
	// Something else the builder has staged stays out of afm's commit.
	write(t, dir, "later.go", "package later\n")
	git(t, dir, "add", "later.go")

	committed, err := Committed(ctx, dir, "main", files)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(committed); !slices.Equal(got, []string{"tests/.logs/api.log", "tracked.log"}) {
		t.Fatalf("Committed = %v", got)
	}
	if err := Drop(ctx, dir, "main", "chore: drop afm's check output (DEV-2)", committed); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if diff := git(t, dir, "diff", "--name-only", "main...HEAD"); diff != "mine.go" {
		t.Errorf("branch changes %q, want only the builder's file", diff)
	}
	if subject := git(t, dir, "log", "-1", "--format=%s"); subject != "chore: drop afm's check output (DEV-2)" {
		t.Errorf("subject = %q", subject)
	}
	if staged := git(t, dir, "diff", "--cached", "--name-only"); staged != "later.go" {
		t.Errorf("staged = %q, want the builder's staged file left alone", staged)
	}
	if again, _ := Committed(ctx, dir, "main", files); len(again) != 0 {
		t.Errorf("Committed after Drop = %v", paths(again))
	}
}

// fakeStore keeps events in memory, as the run's store would.
type fakeStore struct{ events []store.Event }

func (f *fakeStore) ListSubjectEvents(_ context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error) {
	var out []store.Event
	for _, e := range f.events {
		if e.RunID == runID && e.Subject == subject && slices.Contains(kinds, e.Kind) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeStore) add(t *testing.T, key string, w Wrote) {
	t.Helper()
	body, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	f.events = append(f.events, store.Event{ID: int64(len(f.events) + 1), RunID: 1, Kind: EventWrote, Subject: key, Body: string(body)})
}

func (f *fakeStore) edit(t *testing.T, key string, ed Edit) {
	t.Helper()
	body, err := json.Marshal(ed)
	if err != nil {
		t.Fatal(err)
	}
	f.events = append(f.events, store.Event{ID: int64(len(f.events) + 1), RunID: 1, Kind: EventBuilderWrote, Subject: key, Body: string(body)})
}

func TestWrittenLeavesOutWhatTheBuilderWroteOnceTheCheckStarted(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 11, 58, 0, 0, time.UTC)
	cases := map[string]struct {
		edits []Edit
		want  []File
	}{
		"no builder writes": {
			want: []File{{Path: "a.go", Before: "x", After: "1", Check: "make lint", Run: 1}},
		},
		"a write before the check started": {
			edits: []Edit{{Paths: []string{"a.go"}, At: t0.Add(-time.Second)}},
			want:  []File{{Path: "a.go", Before: "x", After: "1", Check: "make lint", Run: 1}},
		},
		"a write while the check ran": {
			edits: []Edit{{Paths: []string{"a.go"}, At: t0.Add(time.Second)}},
		},
		"a write to another file": {
			edits: []Edit{{Paths: []string{"b.go"}, At: t0.Add(time.Second)}},
			want:  []File{{Path: "a.go", Before: "x", After: "1", Check: "make lint", Run: 1}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st := &fakeStore{}
			st.add(t, "DEV-2", Wrote{Check: "make lint", Started: t0, Files: []File{{Path: "a.go", Before: "x", After: "1"}}})
			for _, ed := range tc.edits {
				st.edit(t, "DEV-2", ed)
			}
			got, err := Written(context.Background(), st, 1, "DEV-2")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Written = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestWrittenPutsBackOnlyToTheBuildersOwnContentsAfterABuilderWrite(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 11, 58, 0, 0, time.UTC)
	st := &fakeStore{}
	st.add(t, "DEV-2", Wrote{Check: "make test", Started: t0, Files: []File{{Path: "a.log", After: "1"}}})
	st.edit(t, "DEV-2", Edit{Paths: []string{"a.log"}, At: t0.Add(time.Minute)})
	st.add(t, "DEV-2", Wrote{Check: "make lint", Started: t0.Add(2 * time.Minute), Files: []File{{Path: "a.log", Before: "1", After: "2"}}})
	// A record from before checks had a start loses to any builder write.
	st.add(t, "DEV-2", Wrote{Check: "make test", Files: []File{{Path: "a.log", Before: "2", After: "3"}}})
	got, err := Written(context.Background(), st, 1, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	want := []File{{Path: "a.log", Before: "1", After: "2", Check: "make lint", Run: 3}}
	if !slices.Equal(got, want) {
		t.Errorf("Written = %+v, want %+v", got, want)
	}
}

func TestAfterCommandNamesWhatTheCommandWroteAndNothingElse(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	write(t, dir, "mine.go", "package mine\n")
	write(t, dir, "tracked.log", "changed earlier\n")
	if _, err := BeforeCommand(ctx, dir, Command{ID: "builder-DEV-2-toolu_1"}, nil); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "new.go", "package mine\n")
	write(t, dir, "README.md", "edited\n")
	if err := os.Remove(filepath.Join(dir, "tracked.log")); err != nil {
		t.Fatal(err)
	}
	if out := git(t, dir, "status", "--porcelain", "--untracked-files=all"); strings.Contains(out, "afm-commands") {
		t.Errorf("the saved look shows in git status: %s", out)
	}
	got, err := AfterCommand(ctx, dir, "builder-DEV-2-toolu_1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"README.md", "new.go", "tracked.log"}; !slices.Equal(got, want) {
		t.Errorf("AfterCommand = %v, want %v", got, want)
	}
	if _, err := AfterCommand(ctx, dir, "builder-DEV-2-toolu_1"); err == nil {
		t.Error("a second AfterCommand found a look, want it used up")
	}
}

func TestACommandIsHeldWhileACheckRunsAndGoesAheadAfter(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	var during error
	if _, err := Run(ctx, dir, "make lint", func() { _, during = BeforeCommand(ctx, dir, Command{ID: "c1"}, nil) }); err != nil {
		t.Fatal(err)
	}
	var running *CheckRunningError
	if !errors.As(during, &running) || running.Check != "make lint" {
		t.Fatalf("BeforeCommand during the check = %v, want the check named", during)
	}
	if _, err := AfterCommand(ctx, dir, "c1"); err == nil {
		t.Error("a held command left a look behind, which would hold checks")
	}
	if _, err := BeforeCommand(ctx, dir, Command{ID: "c2"}, nil); err != nil {
		t.Errorf("BeforeCommand after the check = %v, want it to go ahead", err)
	}
}

func TestACheckWaitsForARunningCommandButNotForAStaleLook(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	if _, err := BeforeCommand(ctx, dir, Command{ID: "c1"}, nil); err != nil {
		t.Fatal(err)
	}
	gitDir, err := gitDirOf(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	c1 := filepath.Join(gitDir, looksDir, "c1.json")
	var lookDuringCheck error
	first := make(chan struct{})
	go func() {
		_, _ = Run(ctx, dir, "make lint", func() { _, lookDuringCheck = os.Stat(c1) })
		close(first)
	}()
	// The check's mark says it has started and is waiting on the command.
	waitFor(t, func() bool { return len(fresh(filepath.Join(gitDir, checksDir), staleCheck)) > 0 })
	if _, err := AfterCommand(ctx, dir, "c1"); err != nil {
		t.Fatal(err)
	}
	<-first
	if !errors.Is(lookDuringCheck, fs.ErrNotExist) {
		t.Errorf("the check ran while the command's look was still there (stat: %v)", lookDuringCheck)
	}

	// A look whose post hook never came stops holding checks once stale.
	if _, err := BeforeCommand(ctx, dir, Command{ID: "c2"}, nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-staleLook - time.Minute)
	if err := os.Chtimes(filepath.Join(gitDir, looksDir, "c2.json"), old, old); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = Run(ctx, dir, "make lint", func() {})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the check is still waiting on a stale look")
	}
}

// waitFor returns once cond holds. The deadline only bounds a broken test;
// nothing is decided by how long cond takes.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("gave up waiting")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWrittenJoinsChecksThatWroteTheSameFileInARow(t *testing.T) {
	st := &fakeStore{}
	st.add(t, "DEV-2", Wrote{Check: "make test", Files: []File{{Path: "a.log", After: "1"}, {Path: "b.out", Before: "x", After: "2"}}})
	// A second check appends to a.log; the builder changed b.out in between.
	st.add(t, "DEV-2", Wrote{Check: "make lint", Files: []File{{Path: "a.log", Before: "1", After: "3"}, {Path: "b.out", Before: "y", After: "4"}}})
	st.add(t, "DEV-9", Wrote{Check: "make test", Files: []File{{Path: "c.log", After: "5"}}})
	got, err := Written(context.Background(), st, 1, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	want := []File{{Path: "a.log", After: "3", Check: "make lint", Run: 2}, {Path: "b.out", Before: "y", After: "4", Check: "make lint", Run: 2}}
	if !slices.Equal(got, want) {
		t.Errorf("Written = %+v, want %+v", got, want)
	}
}

func TestDropperCommitsInTheRepoShapeAndDoesNothingWithoutCheckOutput(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	st := &fakeStore{}
	d := NewDropper(st, 1, "main", naming.Shapes{Commit: "{type}({scope}): {summary} ({KEY})"})
	write(t, dir, "mine.go", "package mine\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "feat: mine (DEV-2)")
	head := git(t, dir, "rev-parse", "HEAD")
	if err := d.Drop(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Fatalf("Drop with nothing recorded: %v", err)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != head {
		t.Error("Drop committed with no check output")
	}

	files := check(t, dir, func() { write(t, dir, "tests/.logs/api.log", "log\n") })
	st.add(t, "DEV-2", Wrote{Check: "make test", Files: files})
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "fix: logs (DEV-2)")
	if err := d.Drop(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	subject := git(t, dir, "log", "-1", "--format=%s")
	if !d.shapes.CommitMatches("DEV-2", subject) || !strings.HasPrefix(subject, "chore") {
		t.Errorf("subject %q is not a chore in the repo's shape", subject)
	}
	// Every field is filled: the scope is the module the output was in.
	if want := "chore(tests): drop afm's check output (DEV-2)"; subject != want {
		t.Errorf("subject %q, want %q", subject, want)
	}
	if diff := git(t, dir, "diff", "--name-only", "main...HEAD"); diff != "mine.go" {
		t.Errorf("branch changes %q, want only mine.go", diff)
	}
}
