package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/golist"
)

// fakePackages is a clone's Go packages: what each test package reaches,
// by import path. One it does not know fails, as go list would.
type fakePackages struct {
	mu    sync.Mutex
	reach map[string]golist.Reach
	asked []string
}

func (f *fakePackages) TestReach(_ context.Context, pkg string) (golist.Reach, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, pkg)
	r, ok := f.reach[pkg]
	if !ok {
		return golist.Reach{}, errors.New("no module holds " + pkg)
	}
	return r, nil
}

// lockLog is the end of a shard's log: the
// lock test failed in a package the branch never touched, while the log
// still names a changed test file, as go test -v prints its file:line.
const lockLog = `2026-12-09T20:30:00.1000000Z === RUN   TestHoldCancel
2026-12-09T20:30:00.2000000Z     repository_hold_cancel_integration_test.go:95: fixture removed
2026-12-09T20:30:00.3000000Z --- PASS: TestHoldCancel (0.10s)
2026-12-09T20:30:00.4000000Z ok  	convoy-service/internal/modules/platecontrol	3s
2026-12-09T20:30:01.0000000Z === RUN   TestRepository_TryLockRun_FreedWhenTheHoldingPodDies
2026-12-09T20:30:01.1000000Z     repository_run_lock_integration_test.go:61:
2026-12-09T20:30:01.1100000Z         	Error:      	Should be true
2026-12-09T20:30:01.2000000Z --- FAIL: TestRepository_TryLockRun_FreedWhenTheHoldingPodDies (0.02s)
2026-12-09T20:30:01.3000000Z panic: runtime error: invalid memory address or nil pointer dereference [recovered, repanicked]
2026-12-09T20:30:01.4000000Z FAIL	convoy-service/internal/modules/regdispatch	44s
2026-12-09T20:30:02.0000000Z ##[error]Process completed with exit code 1.
`

const lockPkg = "convoy-service/internal/modules/regdispatch"

// lockChanged are the files #1845 changed that matter here.
var lockChanged = []string{
	"convoy/internal/modules/platecontrol/repository_hold_cancel_integration_test.go",
	"convoy/internal/modules/fdotfilehold/constants.go",
	"convoy/docs/swagger.json",
}

// lockReach is what the lock test reaches: its own package and the
// database helpers, none of them changed.
var lockReach = golist.Reach{Dirs: []string{"convoy/internal/db", "convoy/internal/modules/regdispatch"}}

func lockFailed(job int64) github.CIStatus {
	return github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: lockChanged,
		Failed: []github.FailedCheck{{Name: "Integration Shard 3", JobID: job, Log: lockLog}}}
}

func outsideRig(t *testing.T, reach golist.Reach, statuses ...github.CIStatus) (*rig, *fakeCI, *Scheduler) {
	t.Helper()
	r, ci, s := ciRig(t, statuses...)
	s.d.Packages = &fakePackages{reach: map[string]golist.Reach{lockPkg: reach}}
	return r, ci, s
}

func TestGoFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		log  string
		want []goFailure
	}{
		{"the lock test", lockLog, []goFailure{{Pkg: lockPkg, Tests: []string{"TestRepository_TryLockRun_FreedWhenTheHoldingPodDies"}}}},
		{"subtests count as their test", "    --- FAIL: TestA/one (0s)\n--- FAIL: TestA (0s)\n--- FAIL: TestB (0s)\nFAIL\texample.com/p\t1s\n",
			[]goFailure{{Pkg: "example.com/p", Tests: []string{"TestA", "TestB"}}}},
		{"a package that would not build", "FAIL\texample.com/p [build failed]\n", []goFailure{{Pkg: "example.com/p"}}},
		{"two packages", "--- FAIL: TestA (0s)\nFAIL\texample.com/a\t1s\nok  \texample.com/b\t1s\n--- FAIL: TestC (0s)\nFAIL\texample.com/c\t2s\n",
			[]goFailure{{Pkg: "example.com/a", Tests: []string{"TestA"}}, {Pkg: "example.com/c", Tests: []string{"TestC"}}}},
		{"a failed test with no package line, as a cut log", "--- FAIL: TestA (0s)\n", nil},
		{"no Go tests", "npm ERR! test failed\n", nil},
		{"a bare FAIL line names no package", "--- FAIL: TestA (0s)\nFAIL\nFAIL\texample.com/a\t1s\n",
			[]goFailure{{Pkg: "example.com/a", Tests: []string{"TestA"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := goFailures(tc.log)
			if !slices.EqualFunc(got, tc.want, func(a, b goFailure) bool { return a.Pkg == b.Pkg && slices.Equal(a.Tests, b.Tests) }) {
				t.Errorf("goFailures = %+v, want %+v", got, tc.want)
			}
			if ok != (tc.want != nil) {
				t.Errorf("goFailures ok = %v, want %v", ok, tc.want != nil)
			}
		})
	}
}

func TestOutsideTheChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		reach   golist.Reach
		changed []string
		want    bool
	}{
		{"nothing it reaches changed", lockReach, lockChanged, true},
		{"its own package changed", lockReach, []string{"convoy/internal/modules/regdispatch/repository.go"}, false},
		{"a package it imports changed", lockReach, []string{"convoy/internal/db/db.go"}, false},
		{"a file it embeds changed", golist.Reach{Dirs: lockReach.Dirs, Files: []string{"convoy/internal/sql/q.tmpl"}},
			[]string{"convoy/internal/sql/q.tmpl"}, false},
		{"test data of a package it imports changed", lockReach, []string{"convoy/internal/db/testdata/rows.json"}, false},
		{"a module file changed", lockReach, []string{"convoy/go.sum"}, false},
		{"a migration changed", lockReach, []string{"convoy/migrations/20261209_add.go"}, false},
		{"an SQL file changed", lockReach, []string{"convoy/internal/other/q.sql"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pk := &fakePackages{reach: map[string]golist.Reach{lockPkg: tc.reach}}
			f := github.FailedCheck{Name: "shard", JobID: 1, Log: lockLog}
			_, got := outsideChange(context.Background(), pk, f, tc.changed)
			if got != tc.want {
				t.Errorf("outsideChange = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOutsideTheChangeIsUnsureWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	f := github.FailedCheck{Name: "shard", JobID: 1, Log: lockLog}
	if _, ok := outsideChange(context.Background(), nil, f, lockChanged); ok {
		t.Error("with no clone to ask, a failure counts as outside the change; want inside")
	}
	if _, ok := outsideChange(context.Background(), &fakePackages{}, f, lockChanged); ok {
		t.Error("when go list cannot place the package, a failure counts as outside the change; want inside")
	}
	other := github.FailedCheck{Name: "lint", JobID: 2, Log: "golangci-lint: 3 issues\n"}
	if _, ok := outsideChange(context.Background(), &fakePackages{reach: map[string]golist.Reach{lockPkg: lockReach}}, other, lockChanged); ok {
		t.Error("a log with no failed Go test counts as outside the change; want inside")
	}
}

// The #1845 case: a test the branch cannot reach fails, its log names a
// changed file, so the old rule sent it to a fix round. It is rerun now,
// and passes.
func TestAFailingTestOutsideTheChangeIsRerunAndPasses(t *testing.T) {
	t.Parallel()
	r, ci, s := outsideRig(t, lockReach, lockFailed(7), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round spent", got)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || acts[0].Action != CIActionRerun || acts[0].Rule != RuleOutsideChange || acts[0].Attempt != 1 {
		t.Fatalf("CI actions = %+v, want one rerun under %s, attempt 1", acts, RuleOutsideChange)
	}
	c := acts[0].Checks
	if len(c) != 1 || c[0].Name != "Integration Shard 3" || !slices.Equal(c[0].Tests, []string{lockPkg + ".TestRepository_TryLockRun_FreedWhenTheHoldingPodDies"}) {
		t.Errorf("rerun checks = %+v, want the shard with its failing test", c)
	}
	for _, want := range []string{"TestRepository_TryLockRun_FreedWhenTheHoldingPodDies", "rerun 1 of 2"} {
		if !strings.Contains(c[0].Why, want) {
			t.Errorf("why = %q, want it to hold %q", c[0].Why, want)
		}
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// One that fails on every attempt is rerun twice, then goes to the builder
// with a note that it failed each time outside the change.
func TestAFailingTestOutsideTheChangeThatKeepsFailingGoesToTheBuilderAfterTwoReruns(t *testing.T) {
	t.Parallel()
	r, ci, s := outsideRig(t, lockReach, lockFailed(7), lockFailed(8), lockFailed(9), passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7, 8}) {
		t.Errorf("reran %v, want jobs 7 and 8, twice in all", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{"outside the change", "all 3 attempts", "TestRepository_TryLockRun_FreedWhenTheHoldingPodDies"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt does not hold %q:\n%s", want, prompts[0])
		}
	}
	var attempts []int
	for _, a := range CIActions(r.ciEvents(t)) {
		if a.Action == CIActionRerun {
			attempts = append(attempts, a.Attempt)
		}
		if a.Action == CIActionFixRound && (len(a.Checks) != 1 || !strings.Contains(a.Checks[0].Why, "all 3 attempts")) {
			t.Errorf("fix round checks = %+v, want why to say it failed on all 3 attempts", a.Checks)
		}
	}
	if !slices.Equal(attempts, []int{1, 2}) {
		t.Errorf("rerun attempts = %v, want [1 2]", attempts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A failing test that imports what the branch changed is the builder's at
// once: no rerun.
func TestAFailingTestTheChangeReachesGoesToTheBuilderWithNoRerun(t *testing.T) {
	t.Parallel()
	reach := golist.Reach{Dirs: []string{"convoy/internal/modules/fdotfilehold", "convoy/internal/modules/regdispatch"}}
	r, ci, s := outsideRig(t, reach, lockFailed(7), passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none", got)
	}
	if got := r.resumes(); len(got) != 1 || strings.Contains(got[0], "outside the change") {
		t.Errorf("resumes = %q, want one fix round with no note about the change", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
