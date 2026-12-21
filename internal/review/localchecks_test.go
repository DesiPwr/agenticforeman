package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// QA is told which checks run only locally and afm's record of
// each on the commit under review, so a criterion one of them shows is
// left to the CI step by its name and cited from afm's record. The gate
// never runs a local-only check itself.
func TestQAIsToldLocalOnlyChecksAndTheirRecordedRuns(t *testing.T) {
	t.Parallel()
	i := in(t)
	marker := filepath.Join(t.TempDir(), "ran")
	tree, err := checkoutput.ReadTree(context.Background(), i.Dir)
	if err != nil {
		t.Fatal(err)
	}
	runs := map[string]checkrun.Result{
		"make e2e": {Name: "make e2e", Command: "make e2e", By: "builder", Passed: true, Took: 90 * time.Second, Before: &tree, After: &tree},
	}
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{
		Checks: []Check{{Name: "true", Command: "true"}}, MaxRounds: 0, CheckTimeout: 10 * time.Second,
		LocalChecks: []Check{{Name: "make e2e", Command: "touch " + marker}, {Name: "make smoke", Command: "touch " + marker}},
		LastResult: func(_ context.Context, key, name string) (checkrun.Result, bool) {
			r, ok := runs[name]
			return r, ok && key == i.Key
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.Run(context.Background(), i); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the gate ran a local-only check itself")
	}
	if len(agents.qaStarts) != 1 {
		t.Fatalf("QA starts = %d, want 1", len(agents.qaStarts))
	}
	prompt := agents.qaStarts[0].Prompt
	for _, want := range []string{"only locally", "make e2e: passed on " + tree.Head[:12] + " in 1m30s (run by builder through run_check, recorded by afm)",
		"make smoke: no run recorded by afm on this commit", "ci_step"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("QA prompt lacks %q:\n%s", want, prompt)
		}
	}
}

// A gate skill finds a local-only check that passed on the commit in its
// ran-checks file; one that failed or never ran is left out.
func TestLocalRanListsPassingRunsOnTheCommit(t *testing.T) {
	t.Parallel()
	i := in(t)
	tree, err := checkoutput.ReadTree(context.Background(), i.Dir)
	if err != nil {
		t.Fatal(err)
	}
	runs := map[string]checkrun.Result{
		"make e2e":   {Name: "make e2e", Command: "make e2e", Passed: true, Before: &tree, After: &tree},
		"make smoke": {Name: "make smoke", Command: "make smoke", Before: &tree, After: &tree},
	}
	g, err := New(&fakeAgents{t: t}, Config{Checks: []Check{{Name: "true", Command: "true"}}, CheckTimeout: time.Second,
		LocalChecks: []Check{{Name: "make e2e", Command: "make e2e"}, {Name: "make smoke", Command: "make smoke"}, {Name: "make perf", Command: "make perf"}},
		LastResult:  func(_ context.Context, _, name string) (checkrun.Result, bool) { r, ok := runs[name]; return r, ok },
	})
	if err != nil {
		t.Fatal(err)
	}
	got := g.localRan(context.Background(), i)
	if len(got) != 1 || got[0].Name != "make e2e" || got[0].Commit != tree.Head || !got[0].Passed {
		t.Errorf("localRan = %+v, want only make e2e passed on %s", got, tree.Head)
	}
}

// With no local-only check, QA's prompt says nothing about them.
func TestQAIsToldNothingOfLocalChecksWhenThereAreNone(t *testing.T) {
	t.Parallel()
	i := in(t)
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{Checks: []Check{{Name: "true", Command: "true"}}, MaxRounds: 0, CheckTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := g.Run(context.Background(), i); err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	if len(agents.qaStarts) != 1 || strings.Contains(agents.qaStarts[0].Prompt, "only locally") {
		t.Errorf("QA prompt names local-only checks with none set:\n%v", agents.qaStarts)
	}
}

// A run on another commit, or one that changed the worktree, is not a
// record of this commit.
func TestLocalRunLine(t *testing.T) {
	t.Parallel()
	head := checkoutput.Tree{Head: "aaaaaaaaaaaaaaaa"}
	old := checkoutput.Tree{Head: "bbbbbbbbbbbbbbbb"}
	dirty := checkoutput.Tree{Head: head.Head, Files: map[string]string{"x": "M "}}
	tests := []struct {
		name string
		res  *checkrun.Result
		want string
	}{
		{"none", nil, "no run recorded by afm on this commit"},
		{"passed here", &checkrun.Result{Passed: true, By: "builder", Before: &head, After: &head}, "passed on aaaaaaaaaaaa"},
		{"failed here", &checkrun.Result{By: "builder", Before: &head, After: &head}, "failed on aaaaaaaaaaaa"},
		{"older commit", &checkrun.Result{Passed: true, Before: &old, After: &old}, "no run recorded by afm on this commit"},
		{"dirty", &checkrun.Result{Passed: true, Before: &dirty, After: &dirty}, "no run recorded by afm on this commit"},
	}
	for _, tt := range tests {
		if got := localRunLine(Check{Name: "make e2e"}, tt.res, head.Head); !strings.Contains(got, tt.want) {
			t.Errorf("%s: localRunLine = %q, want %q", tt.name, got, tt.want)
		}
	}
}
