package github

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// e2eLog is an e2e job as Actions logs it: the test step
// fails one test, then uploads and cleanup run after it. The last
// 40 lines of it are all upload and cleanup.
func e2eLog() string {
	var b strings.Builder
	w := func(s string) { b.WriteString("2026-12-12T10:00:00.1234567Z " + s + "\n") }
	w("Current runner version: '2.321.0'")
	w("##[group]Run actions/checkout@v4")
	w("with:")
	w("##[endgroup]")
	w("Syncing repository: o/r")
	w("##[group]Run make e2e")
	w("make e2e")
	w("shell: /usr/bin/bash -e {0}")
	w("##[endgroup]")
	w("Running 47 tests using 4 workers")
	w("  ✓  1 [chromium] › home.spec.ts:3:1 › shows Home (2s)")
	w("  ✘  2 [chromium] › work.spec.ts:9:1 › lists every ticket (5s)")
	w("  1) [chromium] › work.spec.ts:9:1 › lists every ticket")
	w("    Error: expect(locator).toHaveText(expected) failed")
	w("    Expected: \"DEV-382\"")
	w("    Received: \"\"")
	w("  1 failed")
	w("  46 passed (1.2m)")
	w("make: *** [Makefile:40: e2e] Error 1")
	w("##[error]Process completed with exit code 2.")
	for i := range 3 {
		w(fmt.Sprintf("##[group]Run actions/upload-logs@v4 (%d)", i))
		w("with:")
		w("  name: e2e-diagnostics")
		w("##[endgroup]")
		for j := range 12 {
			w(fmt.Sprintf("Uploading diagnostics part %d of %d", j, i))
		}
		w("Upload finished")
	}
	w("Post job cleanup.")
	w("Cleaning up orphan processes")
	return b.String()
}

func TestFailedStepKeepsTheFailureNotTheUploads(t *testing.T) {
	t.Parallel()
	got := StepLog(e2eLog(), logBytes)
	for _, want := range []string{"✘  2 [chromium] › work.spec.ts:9:1 › lists every ticket", "Error: expect(locator).toHaveText(expected) failed",
		"##[error]Process completed with exit code 2."} {
		if !strings.Contains(got, want) {
			t.Errorf("StepLog lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"Uploading diagnostics", "upload-logs", "Cleaning up orphan processes", "Syncing repository", "2026-12-12T"} {
		if strings.Contains(got, not) {
			t.Errorf("StepLog holds %q, from outside the failed step:\n%s", not, got)
		}
	}
}

// longStep is a failed step of n lines whose one failure is at line fail of
// the step, followed by an upload step.
func longStep(n, fail int) string {
	var b strings.Builder
	b.WriteString("##[group]Run go test ./...\n##[endgroup]\n")
	for i := range n {
		switch i {
		case fail:
			b.WriteString("--- FAIL: TestLogin (0.01s)\n")
		case fail + 1:
			b.WriteString("    login_test.go:12: want 200, got 500\n")
		default:
			fmt.Fprintf(&b, "ok   pkg/p%d 0.1s\n", i)
		}
	}
	b.WriteString("FAIL\n##[error]Process completed with exit code 1.\n")
	b.WriteString("##[group]Run actions/upload-logs@v4\n##[endgroup]\nUploading\n")
	return b.String()
}

func TestALongStepKeepsItsFirstFailureAndItsEnd(t *testing.T) {
	t.Parallel()
	got := StepLog(longStep(2000, 300), logBytes)
	for _, want := range []string{"--- FAIL: TestLogin", "login_test.go:12: want 200, got 500", "ok   pkg/p1999 0.1s",
		"##[error]Process completed with exit code 1.", "ci_log"} {
		if !strings.Contains(got, want) {
			t.Errorf("StepLog lacks %q:\n%s", want, got)
		}
	}
	// The step starts at line 1 of the log with its header, which is kept;
	// the failure is at line 303, so lines 2 to 292 are cut.
	if !strings.HasPrefix(got, "##[group]Run go test ./...\n[afm cut lines 2 to 292 of this job's log") {
		t.Errorf("StepLog does not say which lines it cut:\n%s", got)
	}
	if strings.Contains(got, "ok   pkg/p100 0.1s") || strings.Contains(got, "ok   pkg/p1000 0.1s") || strings.Contains(got, "Uploading") {
		t.Errorf("StepLog keeps lines far from the failure and the end:\n%s", got)
	}
	if len(got) > logBytes {
		t.Errorf("StepLog is %d bytes, want at most %d", len(got), logBytes)
	}
}

func TestStepLogOfAShortLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, log, want string
	}{
		{"no step marked keeps it all", "setup\nREVIEW-FINDINGS: one\n", "setup\nREVIEW-FINDINGS: one"},
		{"a failed step alone", "##[group]Run make lint\n##[endgroup]\nbad.go:1: unused\n##[error]Process completed with exit code 1.\nPost job cleanup.\n",
			"##[group]Run make lint\n##[endgroup]\nbad.go:1: unused\n##[error]Process completed with exit code 1."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := StepLog(tt.log, logBytes); got != tt.want {
				t.Errorf("StepLog = %q, want %q", got, tt.want)
			}
		})
	}
}

// A long step with no failure marked keeps its end.
func TestALongStepWithNoMarkKeepsItsEnd(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := range 500 {
		fmt.Fprintf(&b, "step output %d\n", i)
	}
	got := StepLog(b.String(), logBytes)
	if !strings.HasSuffix(got, "step output 499") || strings.Contains(got, "step output 10\n") || !strings.Contains(got, "afm cut lines 1 to ") {
		t.Errorf("StepLog = %s", got)
	}
}

// A line far longer than the prompt's limit is cut itself, so the excerpt
// still fits.
func TestStepLogCutsAHugeLine(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestX\n" + strings.Repeat("y", 20000) + "\nFAIL\n"
	if got := StepLog(log, logBytes); len(got) > logBytes || !strings.Contains(got, "--- FAIL: TestX") {
		t.Errorf("StepLog is %d bytes: %.200s", len(got), got)
	}
}

// CIStatus quotes the failed step, and keeps the whole log for the
// builder to read more of with ci_log.
func TestCIStatusQuotesTheFailedStep(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"e2e","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}]}`, noStatuses)
	put(t, dir, jobLog, ok(e2eLog()))
	put(t, dir, filesFile, ok(`[]`))
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 1 {
		t.Fatalf("Failed = %+v", st.Failed)
	}
	f := st.Failed[0]
	if !strings.Contains(f.Log, "Error: expect(locator)") || strings.Contains(f.Log, "Uploading diagnostics") {
		t.Errorf("Log = %s, want the failed step only", f.Log)
	}
	if !strings.Contains(f.Full, "Uploading diagnostics") || !strings.HasPrefix(f.Full, "Current runner version") {
		t.Errorf("Full = %.200s, want the whole log without timestamps", f.Full)
	}
}

// A check started by hand on the pull request's head (workflow_dispatch) is
// a check run on that commit like any other, so its log is read the same way.
func TestCIStatusReadsADispatchedRunsLog(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"e2e","status":"completed","conclusion":"failure","head_sha":"h1",`+
		`"app":{"slug":"github-actions"},"check_suite":{"id":70}}]}`, noStatuses)
	put(t, dir, jobLog, ok(e2eLog()))
	put(t, dir, filesFile, ok(`[]`))
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 1 || st.Failed[0].JobID != 7 || !strings.Contains(st.Failed[0].Log, "work.spec.ts:9:1") {
		t.Errorf("Failed = %+v, want e2e with its failed step", st.Failed)
	}
}
