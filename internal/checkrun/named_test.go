package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testAsk asks for one test with the one-test command named cmd, repeated
// n times.
func testAsk(cmd string, n int) Request {
	q := asker
	q.Test, q.Package, q.TestCommand, q.Repeat = "feature_31", "e2e/f.spec.ts", cmd, n
	return q
}

// namedSet has a default one-test command and two named ones.
func namedSet(t *testing.T) Set {
	t.Helper()
	set := hostSet(t, Check{Name: "make test", Command: "true"})
	set.TestCommand = "echo default {test} {package}"
	set.TestCommands = map[string]string{"go": "echo go {test} {package}", "e2e": "echo e2e {test} {package}"}
	return set
}

// A project with tests in more than one runner names each one-test
// command, and run_check runs the one asked for; with none named it runs
// the unnamed one as before.
func TestRunnerRunsTheNamedOneTestCommand(t *testing.T) {
	tests := []struct {
		name, cmd, wantOut, wantName string
	}{
		{name: "a named command", cmd: "e2e", wantOut: "e2e feature_31 e2e/f.spec.ts", wantName: "e2e test feature_31"},
		{name: "the default", cmd: "", wantOut: "default feature_31 e2e/f.spec.ts", wantName: "test feature_31"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.record(t, EventChecks, namedSet(t))
			r.start(t, Config{})
			res := r.finished(t, r.record(t, EventRequested, testAsk(tt.cmd, 0)))
			if !res.Passed || res.Output != tt.wantOut || res.Name != tt.wantName {
				t.Errorf("result = %+v, want %q named %q", res, tt.wantOut, tt.wantName)
			}
		})
	}
}

// An unknown name is refused with the names the run has, so the builder
// can pick one.
func TestRunnerRefusesAnUnknownOneTestCommand(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, namedSet(t))
	r.start(t, Config{})
	res := r.finished(t, r.record(t, EventRequested, testAsk("jest", 0)))
	if res.Passed {
		t.Fatalf("passed: %+v", res)
	}
	for _, w := range []string{`no one-test command named "jest"`, "e2e, go"} {
		if !strings.Contains(res.Output, w) {
			t.Errorf("output %q lacks %q", res.Output, w)
		}
	}
}

// A repeated test runs that many times, all of them, and says how many
// passed and what the first failure printed; each run is in afm's record
// with the commit it ran on.
func TestRunnerRepeatsATestAndReportsTheFirstFailure(t *testing.T) {
	r := newRig(t)
	set := namedSet(t)
	gitInit(t, set.Dir)
	// The script and its count live outside the worktree, which stays
	// clean. It fails on its third run only.
	tools := t.TempDir()
	script := filepath.Join(tools, "e2e.sh")
	body := "echo x >> \"$COUNT\"\nn=$(wc -l < \"$COUNT\")\nn=$((n))\necho \"run $n\"\n" +
		"if [ \"$n\" -eq 3 ]; then echo \"flaked on $n\"; exit 1; fi\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	set.TestCommands["e2e"] = "sh " + script + " {test} {package}"
	set.Env = []string{"COUNT=" + filepath.Join(tools, "runs")}
	r.record(t, EventChecks, set)
	r.start(t, Config{})
	res := r.finished(t, r.record(t, EventRequested, testAsk("e2e", 5)))
	if res.Passed {
		t.Errorf("passed with a failing run: %+v", res)
	}
	if res.Repeat != 5 || res.PassedRuns != 4 || len(res.Runs) != 5 {
		t.Fatalf("repeat %d, passed runs %d, runs %+v; want 5, 4 and five runs\n%s", res.Repeat, res.PassedRuns, res.Runs, res.Output)
	}
	for _, w := range []string{"4 of 5 runs passed", "Run 3 failed first", "flaked on 3"} {
		if !strings.Contains(res.Output, w) {
			t.Errorf("output %q lacks %q", res.Output, w)
		}
	}
	if strings.Contains(res.Output, "run 5") {
		t.Errorf("output %q holds a later run's output, want the first failure's", res.Output)
	}
	if res.Before == nil {
		t.Fatal("no tree recorded before the runs")
	}
	for i, run := range res.Runs {
		if run.Passed != (i != 2) || run.Head == "" || run.Head != res.Before.Head || !run.Clean {
			t.Errorf("run %d = %+v, want passed %v on a clean %s", i+1, run, i != 2, res.Before.Head)
		}
	}
}

// A repeat over the run's cap is refused before anything runs.
func TestRunnerRefusesARepeatOverTheCap(t *testing.T) {
	tests := []struct {
		name string
		max  int
		n    int
		want string
	}{
		{name: "over the run's cap", max: 3, n: 4, want: "at most 3"},
		{name: "over the default cap", n: DefaultRepeatMax + 1, want: "at most 20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			set := namedSet(t)
			set.RepeatMax, set.Timeout = tt.max, time.Minute
			r.record(t, EventChecks, set)
			r.start(t, Config{})
			res := r.finished(t, r.record(t, EventRequested, testAsk("go", tt.n)))
			if res.Passed || !strings.Contains(res.Output, tt.want) || len(res.Runs) != 0 {
				t.Errorf("result = %+v, want a refusal saying %q", res, tt.want)
			}
		})
	}
}

// A request for the same test with another command or repeat is another
// request, so it is not waited on as the first.
func TestRequestSameNamesTheCommandAndRepeat(t *testing.T) {
	a := testAsk("e2e", 5)
	for _, b := range []Request{testAsk("go", 5), testAsk("e2e", 4), testAsk("", 5)} {
		if a.Same(b) {
			t.Errorf("%+v is the same as %+v", a, b)
		}
	}
	if !a.Same(testAsk("e2e", 5)) {
		t.Error("the same request is not the same")
	}
}
