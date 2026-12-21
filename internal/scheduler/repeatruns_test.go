package scheduler

import (
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// repeated is a run_check of one test, repeated, whose runs went as passed
// says, each on head and clean.
func repeated(cmd, head string, passed ...bool) checkrun.Result {
	r := ranOn("e2e test feature_31", head, true)
	r.Command, r.Repeat = cmd, len(passed)
	for _, p := range passed {
		r.Runs = append(r.Runs, checkrun.Run{Passed: p, Head: head, Clean: true})
		if p {
			r.PassedRuns++
		}
	}
	r.Passed = r.PassedRuns == r.Repeat
	return r
}

// Afm's record of each repeated test run on the pull request's
// head goes into its summary, so a criterion asking for N runs in a row is
// checked from afm's record, not the builder's words.
func TestWithRepeatedRuns(t *testing.T) {
	t.Parallel()
	flaky := repeated("npx playwright test -g 'feature_31' e2e/f.spec.ts", "h2", true, false, true)
	steady := repeated("npx playwright test -g 'feature_32' e2e/g.spec.ts", "h2", true, true, true)
	old := repeated("npx playwright test -g 'feature_33' e2e/h.spec.ts", "h1", true, true)
	moved := repeated("npx playwright test -g 'feature_34' e2e/i.spec.ts", "h2", true, true)
	moved.Runs[1].Clean = false
	once := ranOn("make e2e", "h2", true)
	got := withRepeatedRuns("Built it.", []checkrun.Result{flaky, steady, old, moved, once}, "h2")
	for _, want := range []string{"Built it.", "## Repeated test runs",
		"`npx playwright test -g 'feature_31' e2e/f.spec.ts` ran 3 times on h2: 2 of 3 passed, run 2 failed first",
		"`npx playwright test -g 'feature_32' e2e/g.spec.ts` ran 3 times on h2: 3 of 3 passed, all in a row",
		"`npx playwright test -g 'feature_34' e2e/i.spec.ts` ran 2 times on h2: 2 of 2 passed, all in a row; 1 ran with uncommitted changes",
		"recorded by afm"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "feature_33") || strings.Contains(got, "make e2e") {
		t.Errorf("summary cites a run on another commit, or one not repeated:\n%s", got)
	}
	if got := withRepeatedRuns("Built it.", []checkrun.Result{old, once}, "h2"); got != "Built it." {
		t.Errorf("with no repeated run on head the summary is unchanged, got:\n%s", got)
	}
}
