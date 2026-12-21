package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// fakeDockerCLI puts a docker on PATH that runs an in-stack check's
// script, its last argument, in place of the check runner's container, so
// sandbox.RunCheck goes through the real docker CLI wrapper and gives the
// output and error a real check does: the CLI's own error, as
// "docker compose ... sh -c exec 2>&1; <cmd>: exit status 137: <stderr>".
func fakeDockerCLI(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a test's own script
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestStackHostCause runs in-stack checks through sandbox.RunCheck and the
// real docker CLI wrapper, and reads why each failed from how it ended:
// afm's time limit, a signal, docker's exit status, or the tests' own
// failure, which is the builder's.
func TestStackHostCause(t *testing.T) {
	fakeDockerCLI(t)
	tests := []struct {
		name, command string
		limit         time.Duration
		want          string
	}{
		{"timed out", "echo '=== RUN TestLogin'; exec sleep 5", 300 * time.Millisecond, HostTimedOut},
		{"killed by a signal", "echo '=== RUN TestLogin'; kill -9 $$", 10 * time.Second, HostKilled},
		{"exit 137", "echo '=== RUN TestLogin'; echo 'Killed' >&2; exit 137", 10 * time.Second, HostExit137},
		{"setup failed", "echo 'Error response from daemon: pull access denied' >&2; exit 125", 10 * time.Second, HostSetup},
		{"a real test failure", "echo '--- FAIL: TestLogin'; exit 1", 10 * time.Second, ""},
		{"a test that names a time-out", "echo 'timed out after 3s'; echo 'exit status 137'; exit 1", 10 * time.Second, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := sandbox.StackStatus{Project: "afm-t", Dir: t.TempDir(), ComposeFile: "compose.json"}
			rc := sandbox.RunCheck(context.Background(), sandbox.CLI(), st, "integration", tt.command, tt.limit, time.Now)
			if rc.Passed {
				t.Fatalf("%s passed: %s", tt.command, rc.Output)
			}
			if got := StackHostCause(rc); got != tt.want {
				t.Errorf("StackHostCause = %q, want %q (exit %d, output %q)", got, tt.want, rc.Exit, rc.Output)
			}
		})
	}
	if got := StackHostCause(sandbox.CheckRun{Passed: true, Exit: 137}); got != "" {
		t.Errorf("StackHostCause of a passed check = %q, want none", got)
	}
}

// TestPlainCheckHostCause runs real commands as the gate does and reads
// the host-side cause from how they ended.
func TestPlainCheckHostCause(t *testing.T) {
	tests := []struct {
		name, command string
		limit         time.Duration
		want          string
	}{
		{"timed out", "sleep 5", 200 * time.Millisecond, HostTimedOut},
		{"killed by a signal", "kill -9 $$", 10 * time.Second, HostKilled},
		{"exit 137", "echo oom; exit 137", 10 * time.Second, HostExit137},
		{"a real test failure", "echo '--- FAIL: TestX'; exit 1", 10 * time.Second, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, ok, host := runCheck(context.Background(), t.TempDir(), nil, tt.command, tt.limit, nil)
			if ok {
				t.Fatalf("%s passed: %s", tt.command, out)
			}
			if host != tt.want {
				t.Errorf("host cause of %q = %q, want %q (output %q)", tt.command, host, tt.want, out)
			}
		})
	}
}

// seqStack answers each in-stack run of a command with the next result
// given for it, the last one from then on.
type seqStack struct {
	mu      sync.Mutex
	results map[string][]stackResult
	runs    int
}

func (f *seqStack) RunInStack(_ context.Context, _, _, command string, _ time.Duration) (sandbox.CheckRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	rs := f.results[command]
	r := rs[0]
	if len(rs) > 1 {
		f.results[command] = rs[1:]
	}
	return r.run(), r.err
}

const stackCmd = "go test ./convoy/..."

// TestHostSideCheckFailuresAreRunAgainNotFixed: a check that timed out or
// was killed is run again, never sent to the builder, and costs no fix
// round; one that failed on its tests still goes to the builder.
func TestHostSideCheckFailuresAreRunAgainNotFixed(t *testing.T) {
	timedOut := stackResult{out: "timed out after 20m0s\n=== RUN TestLogin", exit: -1, timedOut: true}
	cli := "docker compose -p afm-t run --rm afm-check sh -c exec 2>&1; " + stackCmd
	killed := stackResult{out: "=== RUN TestLogin\n" + cli + ": exit status 137: Killed", exit: 137}
	setup := stackResult{out: cli + ": exit status 125: Error response from daemon: pull access denied", exit: 125}
	failing := stackResult{out: "--- FAIL: TestLogin\n" + cli + ": exit status 1:", exit: 1}
	ok := stackResult{out: "ok", passed: true}
	tests := []hostGateCase{
		{name: "timed out then passes", results: []stackResult{timedOut, ok}, passed: true},
		{name: "killed then passes", results: []stackResult{killed, ok}, passed: true},
		{name: "setup failed then passes", results: []stackResult{setup, ok}, passed: true},
		{name: "always timed out", results: []stackResult{timedOut}, host: HostTimedOut},
		{name: "always exit 137", results: []stackResult{killed}, host: HostExit137},
		{name: "a real test failure", results: []stackResult{failing}, resumes: 1, prompt: "--- FAIL: TestLogin"},
		{
			name: "a mix of host-side and real", results: []stackResult{timedOut},
			plain:   []Check{{Name: "unit", Command: "echo '--- FAIL: TestUnit'; exit 1"}},
			resumes: 1, prompt: "--- FAIL: TestUnit", noShow: "timed out after",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkHostGate(t, tt) })
	}
}

// hostGateCase is a gate run whose in-stack check gives results in turn.
// passed: the gate passed; host: the stall's host-side cause; resumes: fix
// rounds given; prompt: what the first says, and noShow what it must not.
type hostGateCase struct {
	name    string
	results []stackResult
	plain   []Check
	passed  bool
	host    string
	resumes int
	prompt  string
	noShow  string
}

func checkHostGate(t *testing.T, tt hostGateCase) {
	t.Helper()
	stack := &seqStack{results: map[string][]stackResult{stackCmd: tt.results}}
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	g, err := New(agents, Config{Checks: append(passing(), tt.plain...), MaxRounds: 1, CheckTimeout: 10 * time.Second,
		StackChecks: []Check{{Name: "integration", Command: stackCmd}}, InStack: stack})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Passed != tt.passed {
		t.Errorf("passed = %v, want %v (%+v)", out.Passed, tt.passed, out)
	}
	if got := out.HostCause(); got != tt.host {
		t.Errorf("HostCause = %q, want %q (failed %+v)", got, tt.host, out.Failed)
	}
	if !tt.passed && tt.host != "" && stack.runs != 1+maxHostReruns {
		t.Errorf("in-stack check ran %d times, want %d", stack.runs, 1+maxHostReruns)
	}
	if len(agents.resumes) != tt.resumes {
		t.Fatalf("%d fix rounds, want %d", len(agents.resumes), tt.resumes)
	}
	if tt.resumes == 0 {
		return
	}
	p := agents.resumes[0].Prompt
	if !strings.Contains(p, tt.prompt) {
		t.Errorf("fix prompt lacks %q:\n%s", tt.prompt, p)
	}
	if tt.noShow != "" && strings.Contains(p, tt.noShow) {
		t.Errorf("fix prompt shows the host-side failure %q:\n%s", tt.noShow, p)
	}
}
