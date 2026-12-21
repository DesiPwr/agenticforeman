package checkrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
)

// gitRepo makes dir a repository with one commit.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"},
		{"commit", "-q", "--allow-empty", "-m", "base"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// A result says the commit and worktree its check ran on, so the review
// gate can tell whether anything changed since.
func TestRunnerRecordsTheTreeACheckRanOn(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "make test", Command: "true"})
	gitRepo(t, set.Dir)
	r.record(t, EventChecks, set)
	r.start(t, Config{})
	res := r.finished(t, r.record(t, EventRequested, ask("make test")))
	if !res.Passed || res.Before == nil || res.After == nil || !res.Before.Clean() {
		t.Fatalf("result = %+v, want a pass with clean trees", res)
	}
	now, err := checkoutput.ReadTree(context.Background(), set.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged(now) {
		t.Errorf("result %+v is not unchanged against the same tree %+v", res, now)
	}
	if err := os.WriteFile(filepath.Join(set.Dir, "new.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if now, _ = checkoutput.ReadTree(context.Background(), set.Dir); res.Unchanged(now) {
		t.Error("result is unchanged after a new file")
	}
}

// A check outside a repository still runs; its result just records no tree.
func TestRunnerRunsACheckOutsideARepository(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "make test", Command: "true"}))
	r.start(t, Config{})
	res := r.finished(t, r.record(t, EventRequested, ask("make test")))
	if !res.Passed || res.Before != nil || res.After != nil {
		t.Errorf("result = %+v, want a pass with no trees", res)
	}
}

// Last is the newest result of a check, by whoever ran it, whether or not
// it passed.
func TestLastIsTheNewestResultOfACheck(t *testing.T) {
	r := newRig(t)
	if _, ok, err := Last(context.Background(), r.st, r.runID, key, "make test"); err != nil || ok {
		t.Fatalf("Last with no results = %v, %v; want none", ok, err)
	}
	r.record(t, EventFinished, Result{Request: 1, Name: "make test", Passed: false})
	r.record(t, EventFinished, Result{Request: 2, Name: "make test", Passed: true})
	r.record(t, EventFinished, Result{Request: 3, Name: "make lint", Passed: false})
	r.record(t, EventFinished, Result{Request: 4, Name: "test TestX", Passed: false})
	got, ok, err := Last(context.Background(), r.st, r.runID, key, "make test")
	if err != nil || !ok || got.Request != 2 || !got.Passed {
		t.Errorf("Last = %+v, %v, %v; want request 2", got, ok, err)
	}
}

// Unchanged needs the same clean commit before the check, after it and now:
// a change while it ran may be an edit it never built.
func TestUnchanged(t *testing.T) {
	clean := checkoutput.Tree{Head: "a"}
	dirty := checkoutput.Tree{Head: "a", Files: map[string]string{"x.go": " M 1"}}
	moved := checkoutput.Tree{Head: "b"}
	for name, tt := range map[string]struct {
		before, after *checkoutput.Tree
		now           checkoutput.Tree
		want          bool
	}{
		"nothing changed":                {&clean, &clean, clean, true},
		"changed while it ran, kept":     {&clean, &dirty, dirty, false},
		"changed while it ran, undone":   {&clean, &dirty, clean, false},
		"no trees":                       {nil, nil, clean, false},
		"dirty before":                   {&dirty, &dirty, dirty, false},
		"committed while it ran":         {&clean, &moved, moved, false},
		"changed since":                  {&clean, &clean, dirty, false},
		"committed since":                {&clean, &clean, moved, false},
		"a tree with no commit is never": {&checkoutput.Tree{}, &checkoutput.Tree{}, checkoutput.Tree{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := (Result{Before: tt.before, After: tt.after}).Unchanged(tt.now); got != tt.want {
				t.Errorf("Unchanged = %v, want %v", got, tt.want)
			}
		})
	}
}
