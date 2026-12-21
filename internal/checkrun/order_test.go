package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// oneTestCase is a repo for run_check's one test: whether it is a
// Go module, the project's named one-test commands, and the stack's
// one-test command, if it has a stack.
type oneTestCase struct {
	name      string
	goModule  bool
	named     map[string]string
	stackTest string
	// wantCmd is in the command run; wantStack says it ran in the stack.
	wantCmd   string
	wantStack bool
	// wantRefused lists what the refusal names, when it is refused.
	wantRefused []string
}

// A one-test request with no command named takes the project's own, then
// the stack recipe's in the stack, and afm's Go default only in a Go
// module; with none of them it is refused, naming the setting to give.
func TestRunnerPicksTheOneTestCommandInOrder(t *testing.T) {
	tests := []oneTestCase{
		{name: "a stack with test_command in a Python repo", stackTest: "pytest -k {test} {package}",
			wantCmd: "pytest -k test_ tests/unit/test_example.py", wantStack: true},
		{name: "a stack with test_command in a Go repo", goModule: true, stackTest: "gotestsum -- -run {test} {package}",
			wantCmd: "gotestsum -- -run test_ tests/unit/test_example.py", wantStack: true},
		{name: "a project override over the stack", named: map[string]string{"pytest": "echo py {test} {package}"},
			stackTest: "pytest -k {test} {package}", wantCmd: "echo py test_ tests/unit/test_example.py"},
		{name: "a Go repo with neither", goModule: true, wantCmd: "go test -run test_ tests/unit/test_example.py"},
		{name: "a non-Go repo with neither",
			wantRefused: []string{"no one-test command", "not a Go module", "test_commands", "test_command"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, d := runOneTest(t, tt)
			if tt.wantRefused != nil {
				checkRefused(t, res, d, tt.wantRefused)
				return
			}
			checkRan(t, res, d, tt)
		})
	}
}

// checkRefused fails t unless nothing ran and the refusal names each of want.
func checkRefused(t *testing.T, res Result, d *fakeDocker, want []string) {
	t.Helper()
	if res.Passed || res.Command != "" || len(d.calls) > 0 {
		t.Fatalf("ran: %+v, docker %v", res, d.calls)
	}
	for _, w := range want {
		if !strings.Contains(res.Output, w) {
			t.Errorf("output %q lacks %q", res.Output, w)
		}
	}
}

// checkRan fails t unless tt's command ran, in the stack when it wants.
func checkRan(t *testing.T, res Result, d *fakeDocker, tt oneTestCase) {
	t.Helper()
	if !strings.Contains(strings.ReplaceAll(res.Command, "'", ""), tt.wantCmd) {
		t.Errorf("ran %q, want %q (output %q)", res.Command, tt.wantCmd, res.Output)
	}
	if ranInStack := len(d.calls) > 0; ranInStack != tt.wantStack {
		t.Errorf("ran in the stack = %v, want %v (docker %v)", ranInStack, tt.wantStack, d.calls)
	}
}

// runOneTest records tt's checks and stack, asks for one test with no
// command named, and returns the result and the docker calls made.
func runOneTest(t *testing.T, tt oneTestCase) (Result, *fakeDocker) {
	t.Helper()
	r := newRig(t)
	set := hostSet(t, Check{Name: "make test", Command: "true"})
	set.TestCommand, set.TestCommands = GoTestCommand, tt.named
	if tt.goModule {
		if err := os.WriteFile(filepath.Join(set.Dir, "go.mod"), []byte("module example.com/x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.record(t, EventChecks, set)
	if tt.stackTest != "" {
		r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: set.Dir,
			ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, TestCommand: tt.stackTest, Timeout: time.Minute})
	}
	d := &fakeDocker{}
	r.start(t, Config{Docker: d})
	q := asker
	q.Test, q.Package = "test_", "tests/unit/test_example.py"
	return r.finished(t, r.record(t, EventRequested, q)), d
}
