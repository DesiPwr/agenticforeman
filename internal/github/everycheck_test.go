package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	runsPage2   = "api-GET-repos_o_r_commits_h1_check-runs_per_page_100_page_2.http"
	statusPage2 = "api-GET-repos_o_r_commits_h1_status_per_page_100_page_2.http"
	suitesFile  = "api-GET-repos_o_r_actions_runs_head_sha_h1_per_page_100.http"
)

// passedRuns are n passing check runs, each of its own name.
func passedRuns(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = checkRunJSON(int64(100+i), fmt.Sprintf("unit %d", i), "completed", "success", "2026-12-20T10:00:00Z")
	}
	return out
}

func runsBody(runs ...string) string { return `{"check_runs":[` + strings.Join(runs, ",") + `]}` }

func failedNames(st CIStatus) []string {
	var out []string
	for _, f := range st.Failed {
		out = append(out, f.Name)
	}
	return out
}

// GitHub lists check runs and statuses 100 to a page: a failure past the
// first page is on the head all the same.
func TestCIStatusReadsEveryPageOfChecks(t *testing.T) {
	t.Parallel()
	statuses := make([]string, 100)
	for i := range statuses {
		statuses[i] = fmt.Sprintf(`{"context":"ci/%d","state":"success"}`, i)
	}
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, runsBody(passedRuns(100)...), `{"statuses":[`+strings.Join(statuses, ",")+`]}`)
	put(t, dir, runsPage2, ok(runsBody(checkRunJSON(7, "shard 2", "completed", "failure", "2026-12-20T10:00:00Z"))))
	put(t, dir, statusPage2, ok(`{"statuses":[{"context":"ci/late","state":"failure"}]}`))
	put(t, dir, filesFile, ok(`[]`))
	put(t, dir, jobLog, ok("boom\n"))

	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if got, want := failedNames(st), []string{"shard 2", "ci/late"}; !slices.Equal(got, want) {
		t.Errorf("Failed = %q, want %q", got, want)
	}
	if st.Reported != 202 {
		t.Errorf("Reported = %d, want every check, 202", st.Reported)
	}
	ch, err := c.Checks(context.Background(), "h1")
	if err != nil || ch.Total != 202 || len(ch.Failing) != 2 {
		t.Errorf("Checks = %d read, failing %q, %v; want the 202 and two failing", ch.Total, ch.Failing, err)
	}
}

// Two workflows may each have a job of one name: a newer pass in one says
// nothing about the other's failure. A newer run of the same workflow for
// the same event does replace the older.
func TestCIStatusKeepsTheFailureOfASameNamedCheckInAnotherWorkflow(t *testing.T) {
	t.Parallel()
	const early, late = "2026-12-20T10:00:00Z", "2026-12-20T10:30:00Z"
	run := func(suite int, event string, workflow int) string {
		return fmt.Sprintf(`{"check_suite_id":%d,"event":%q,"workflow_id":%d}`, suite, event, workflow)
	}
	tests := []struct {
		name   string
		newer  string // conclusion of the newer run
		status string
		suites []string
		failed []string
		pend   []string
	}{
		{"another workflow passed later", "success", "completed",
			[]string{run(1, "pull_request", 10), run(2, "pull_request", 20)}, []string{"shard"}, nil},
		{"another event of the workflow passed later", "success", "completed",
			[]string{run(1, "push", 10), run(2, "pull_request", 10)}, []string{"shard"}, nil},
		{"the workflow ran again and passed", "success", "completed",
			[]string{run(1, "pull_request", 10), run(2, "pull_request", 10)}, nil, nil},
		{"another workflow still running", "", "in_progress",
			[]string{run(1, "pull_request", 10), run(2, "pull_request", 20)}, []string{"shard"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			setCI(t, dir, `[]`, runsBody(
				checkRunJSON(1, "shard", "completed", "failure", early),
				checkRunJSON(2, "shard", tt.status, tt.newer, late)), noStatuses)
			put(t, dir, suitesFile, ok(`{"workflow_runs":[`+strings.Join(tt.suites, ",")+`]}`))
			put(t, dir, filesFile, ok(`[]`))
			put(t, dir, "api-GET-repos_o_r_actions_jobs_1_logs.http", ok("boom\n"))

			st, err := c.CIStatus(context.Background(), 5, nil)
			if err != nil {
				t.Fatalf("CIStatus: %v", err)
			}
			if got := failedNames(st); !slices.Equal(got, tt.failed) || !slices.Equal(st.Pending, tt.pend) {
				t.Errorf("Failed = %q, Pending = %q; want %q, %q", got, st.Pending, tt.failed, tt.pend)
			}
			if st.Reported != 1 {
				t.Errorf("Reported = %d, want the name once", st.Reported)
			}
		})
	}
}
