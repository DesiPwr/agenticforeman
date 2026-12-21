package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// preparing is a manager whose prepare steps are cmds.
func (f fixture) preparing(t *testing.T, cmds ...string) *Manager {
	t.Helper()
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Prepare: cmds})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return m
}

// The pack's prepare steps run on the host in the new worktree, in order,
// once per Create, with the worktree and ticket in their environment.
func TestCreateRunsThePrepareStepsInTheNewWorktree(t *testing.T) {
	f := newFixture(t)
	runs := filepath.Join(t.TempDir(), "runs")
	m := f.preparing(t,
		"mkdir -p lib && printf jar > lib/driver.jar",
		`echo "$AFM_TICKET $AFM_WORKTREE $(pwd -P)" >> `+runs)
	sb, err := m.Create(t.Context(), "DEV-1", "one")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := readFile(t, sb.Dir, "lib/driver.jar"); got != "jar" {
		t.Errorf("lib/driver.jar = %q, want the first step to have written it in the worktree", got)
	}
	data, err := os.ReadFile(runs)
	if err != nil {
		t.Fatalf("the second step never ran: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if want := "DEV-1 " + sb.Dir + " " + resolve(sb.Dir); len(lines) != 1 || lines[0] != want {
		t.Errorf("runs = %q, want one line %q", lines, want)
	}

	// A resumed worktree is prepared again: the steps may have changed.
	if _, err := m.Create(t.Context(), "DEV-1", "one"); err != nil {
		t.Fatalf("Create again: %v", err)
	}
	if data, _ := os.ReadFile(runs); strings.Count(string(data), "\n") != 2 {
		t.Errorf("runs after resuming = %q, want a second line", data)
	}
}

// A failing step stops Create with ErrPrepare and the step's output, runs
// no later step, and still names the worktree so it can be kept.
func TestCreateStopsOnAFailingPrepareStep(t *testing.T) {
	f := newFixture(t)
	later := filepath.Join(t.TempDir(), "later")
	m := f.preparing(t, "echo checksum mismatch for lib/driver.jar >&2; exit 3", "touch "+later)
	sb, err := m.Create(t.Context(), "DEV-2", "two")
	if !errors.Is(err, ErrPrepare) {
		t.Fatalf("Create = %v, want ErrPrepare", err)
	}
	for _, want := range []string{"checksum mismatch for lib/driver.jar", "exit 3", "exit status 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if sb.Dir == "" {
		t.Error("the failed Create named no worktree")
	}
	if _, err := os.Stat(later); err == nil {
		t.Error("a step after the failing one ran")
	}
}

// A failing step's output, which becomes the stall reason, comes back with
// its colour codes gone and cut to the lines that say why.
func TestAFailingPrepareStepSaysWhyInAFewCleanLines(t *testing.T) {
	f := newFixture(t)
	m := f.preparing(t, "i=0; while [ $i -lt 200 ]; do printf '\\033[1;34mINFO\\033[0m fetching %d of 200\\n' $i; i=$((i+1)); done; "+
		"printf '\\033[31mERROR: checksum mismatch for lib/driver.jar\\033[0m\\n' >&2; exit 3")
	_, err := m.Create(t.Context(), "DEV-3", "three")
	if !errors.Is(err, ErrPrepare) {
		t.Fatalf("Create = %v, want ErrPrepare", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "\x1b") || !strings.Contains(msg, "ERROR: checksum mismatch for lib/driver.jar") {
		t.Errorf("error = %q, want the reason with no colour codes", msg)
	}
	if strings.Contains(msg, "fetching 3 of") || len(msg) > 1200 {
		t.Errorf("error is %d characters: %q, want it cut to the lines that say why", len(msg), msg)
	}
}

// Long output keeps its end, where the reason usually is.
func TestOutputKeepsItsTail(t *testing.T) {
	long := strings.Repeat("x", 3*outputTail) + "the reason"
	got := tailN(long, outputTail)
	if len(got) > outputTail+len("...\n") || !strings.HasSuffix(got, "the reason") || !strings.HasPrefix(got, "...") {
		t.Errorf("tailN = %d bytes, want at most %d starting ... and ending with the reason", len(got), outputTail)
	}
	if tailN("short", outputTail) != "short" {
		t.Error("tailN changed short output")
	}
}
