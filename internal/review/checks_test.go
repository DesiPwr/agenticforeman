package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A gate check that leaves a child holding its output passes when its
// script ends, and the child is stopped.
func TestRunCheckEndsWhenTheScriptEndsAndStopsItsChild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	start := time.Now()
	out, ok := RunCheck(context.Background(), dir, nil, "sleep 300 & echo $! > child; echo done", time.Minute)
	if !ok || !strings.Contains(out, "done") || time.Since(start) > 20*time.Second {
		t.Errorf("RunCheck = %q, %v after %v; want a pass with the script's output, soon after it ended", out, ok, time.Since(start))
	}
	b, err := os.ReadFile(filepath.Join(dir, "child")) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatal("the check's child still runs")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
