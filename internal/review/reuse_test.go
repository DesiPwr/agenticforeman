package review

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// events is what a gate recorded, by kind, in order.
type events struct {
	mu   sync.Mutex
	got  []string
	body map[string][]string
}

func (e *events) record(_ context.Context, _, kind, body string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.got = append(e.got, kind)
	if e.body == nil {
		e.body = map[string][]string{}
	}
	e.body[kind] = append(e.body[kind], body)
}

func (e *events) of(kind string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.body[kind])
}

// reuseRig is a gate with one check that appends to a marker file outside
// the worktree, so whether it ran is plain and running it leaves the tree as
// it was. last is what run_check last gave for that check.
type reuseRig struct {
	in     Input
	marker string
	check  Check
	last   *checkrun.Result
	ev     *events
}

func newReuseRig(t *testing.T) *reuseRig {
	t.Helper()
	r := &reuseRig{in: in(t), marker: filepath.Join(t.TempDir(), "ran"), ev: &events{}}
	r.check = Check{Name: "make test", Command: "echo ran >> " + r.marker}
	return r
}

// passedNow is a passing run_check result of the check on the worktree as
// it is now.
func (r *reuseRig) passedNow(t *testing.T) checkrun.Result {
	t.Helper()
	tree, err := checkoutput.ReadTree(context.Background(), r.in.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return checkrun.Result{Request: 7, Name: r.check.Name, Command: r.check.Command, By: "builder", Passed: true, Before: &tree, After: &tree}
}

func (r *reuseRig) run(t *testing.T) bool {
	t.Helper()
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{
		Checks: []Check{r.check}, MaxRounds: 0, CheckTimeout: 10 * time.Second, Record: r.ev.record,
		LastResult: func(_ context.Context, key, name string) (checkrun.Result, bool) {
			if key != r.in.Key || name != r.check.Name || r.last == nil {
				return checkrun.Result{}, false
			}
			return *r.last, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(context.Background(), r.in)
	if err != nil || !out.Passed {
		t.Fatalf("Run = %+v, %v; want a pass", out, err)
	}
	_, statErr := os.Stat(r.marker)
	return statErr == nil
}

// A check that passed through run_check on the same commit with nothing
// changed since is not run again; the gate counts it as passed and says so.
func TestGateReusesACheckThatPassedOnTheSameCleanCommit(t *testing.T) {
	r := newReuseRig(t)
	res := r.passedNow(t)
	r.last = &res
	if r.run(t) {
		t.Fatal("the gate ran a check that already passed on this commit and tree")
	}
	reused := r.ev.of(checkrun.EventReused)
	if len(reused) != 1 {
		t.Fatalf("reuse events = %q, want one", reused)
	}
	var got checkrun.Reused
	if err := json.Unmarshal([]byte(reused[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != r.check.Name || got.Request != 7 || got.By != "gate" {
		t.Errorf("reuse event = %+v, want the check, its run_check request and the gate", got)
	}
	if n := len(r.ev.of(checkrun.EventStarted)); n != 0 {
		t.Errorf("%d check_started events for a reused check, want none", n)
	}
}

// A last result that failed, is on another commit, ran on a changed tree,
// ran another command, or has a change made since, is run again.
func TestGateRunsACheckWhoseLastResultCannotStand(t *testing.T) {
	for name, tt := range map[string]func(t *testing.T, r *reuseRig, res *checkrun.Result){
		"no earlier result": func(_ *testing.T, r *reuseRig, _ *checkrun.Result) { r.last = nil },
		"it failed":         func(_ *testing.T, _ *reuseRig, res *checkrun.Result) { res.Passed = false },
		"another command":   func(_ *testing.T, _ *reuseRig, res *checkrun.Result) { res.Command = "make test-old" },
		"no tree recorded":  func(_ *testing.T, _ *reuseRig, res *checkrun.Result) { res.Before, res.After = nil, nil },
		"a new commit since": func(t *testing.T, r *reuseRig, _ *checkrun.Result) {
			writeFile(t, r.in.Dir, "api.go", "package main\n")
			commitAll(t, r.in.Dir, "more")
		},
		"an uncommitted change since": func(t *testing.T, r *reuseRig, _ *checkrun.Result) {
			writeFile(t, r.in.Dir, "main.go", "package main\n\n// edited\n")
		},
		"it ran while the tree had changes": func(t *testing.T, r *reuseRig, res *checkrun.Result) {
			writeFile(t, r.in.Dir, "main.go", "package main\n\n// edited\n")
			dirty, err := checkoutput.ReadTree(context.Background(), r.in.Dir)
			if err != nil {
				t.Fatal(err)
			}
			res.Before = &dirty
			writeFile(t, r.in.Dir, "main.go", "package main\n")
		},
		// A builder that stopped waiting on run_check edited a source file
		// while the check ran: the check may never have built the edit.
		"an edit made while it ran": func(t *testing.T, r *reuseRig, res *checkrun.Result) {
			writeFile(t, r.in.Dir, "main.go", "package main\n\n// edited mid-run\n")
			edited, err := checkoutput.ReadTree(context.Background(), r.in.Dir)
			if err != nil {
				t.Fatal(err)
			}
			res.After = &edited
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReuseRig(t)
			res := r.passedNow(t)
			r.last = &res
			tt(t, r, &res)
			if !r.run(t) {
				t.Fatal("the gate did not run the check")
			}
			if n := len(r.ev.of(checkrun.EventReused)); n != 0 {
				t.Errorf("%d reuse events, want none", n)
			}
		})
	}
}

// The gate's own check runs leave check_started and check_finished events
// by the gate, so afm status and the event log show a ticket in its checks.
func TestGateLogsTheChecksItRuns(t *testing.T) {
	r := newReuseRig(t)
	if !r.run(t) {
		t.Fatal("the gate did not run the check")
	}
	started, finished := r.ev.of(checkrun.EventStarted), r.ev.of(checkrun.EventFinished)
	if len(started) != 1 || len(finished) != 1 {
		t.Fatalf("started %q, finished %q; want one of each", started, finished)
	}
	var s checkrun.Started
	var f checkrun.Result
	if err := json.Unmarshal([]byte(started[0]), &s); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(finished[0]), &f); err != nil {
		t.Fatal(err)
	}
	if s.Name != r.check.Name || s.Command != r.check.Command || s.Timeout != 10*time.Second || s.At.IsZero() {
		t.Errorf("started = %+v", s)
	}
	if f.Name != r.check.Name || f.By != "gate" || !f.Passed || f.At.IsZero() {
		t.Errorf("finished = %+v", f)
	}
	// Its trees let the next round reuse it when nothing changes.
	now, err := checkoutput.ReadTree(context.Background(), r.in.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Unchanged(now) {
		t.Errorf("finished = %+v, want trees the next round can reuse", f)
	}
}
