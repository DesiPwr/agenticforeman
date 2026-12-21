package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// A CI fix round keeps each failed job's whole log, its own and
// those of the jobs that failed beside it, so the builder can read more of
// it with the hub's ci_log tool, and the prompt says so.
func TestACIFixRoundKeepsTheWholeLogsForCILog(t *testing.T) {
	t.Parallel()
	failed := github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"internal/x/x.go"},
		Failed: []github.FailedCheck{{Name: "e2e", JobID: 20, Log: "✘ work.spec.ts:9 x.go", Full: "setup\n✘ work.spec.ts:9 x.go\nupload",
			Related: []github.JobLog{{Name: "e2e shard 2", JobID: 23, Log: "--- FAIL: TestX x.go", Full: "--- FAIL: TestX x.go\ncleanup"}}}}}
	r, _, s := ciRig(t, failed, passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "ci_log") {
		t.Fatalf("resumes = %q, want one fix round naming ci_log", prompts)
	}
	ctx := context.Background()
	for check, want := range map[string]string{"e2e": "setup\n✘ work.spec.ts:9 x.go\nupload", "e2e shard 2": "--- FAIL: TestX x.go\ncleanup"} {
		got, err := r.store.CILog(ctx, "DEV-1", check)
		if err != nil || got.Log != want || got.Head != "h1" {
			t.Errorf("kept log of %s = %+v, %v; want %q on h1", check, got, err, want)
		}
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The prompt says where a quoted log came from: the failed step, not the
// job's end.
func TestCIFixPromptSaysTheLogIsTheFailedStep(t *testing.T) {
	t.Parallel()
	got := ciFixPrompt(5, []github.FailedCheck{{Name: "e2e", JobID: 7, Log: "x"}}, nil, nil, 1, 2)
	if strings.Contains(got, "the end of its log") || !strings.Contains(got, "failed step") {
		t.Errorf("prompt = %s", got)
	}
}
