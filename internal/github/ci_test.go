package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	ciPull    = `{"number":5,"state":"open","merged":false,"html_url":"u5","head":{"sha":"h1"},"base":{"ref":"main"}}`
	rulesFile = "api-GET-repos_o_r_rules_branches_main.http"
	runsFile  = "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http"
	filesFile = "api-GET-repos_o_r_pulls_5_files_per_page_100_page_1.http"
	jobLog    = "api-GET-repos_o_r_actions_jobs_7_logs.http"
)

func setCI(t *testing.T, dir, rules, runs, statuses string) {
	t.Helper()
	put(t, dir, "api-GET-repos_o_r_pulls_5.http", ok(ciPull))
	put(t, dir, rulesFile, ok(rules))
	put(t, dir, runsFile, ok(runs))
	put(t, dir, statusFile, ok(statuses))
}

func TestCIStatus(t *testing.T) {
	t.Parallel()
	testRun := func(status, conclusion string) string {
		return `{"id":7,"name":"test","status":"` + status + `","conclusion":"` + conclusion + `","app":{"slug":"github-actions"}}`
	}
	lint := `{"id":8,"name":"lint","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}`
	requireTest := `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"test"}]}}]`
	tests := []struct {
		name     string
		rules    string
		runs     string
		statuses string
		pending  []string
		failed   []string
		reported int
		ignore   []string
		results  []CheckResult // checked when set
	}{
		{name: "nothing reported", rules: `[]`, runs: `{"check_runs":[]}`, statuses: noStatuses},
		{name: "running", rules: `[]`, runs: `{"check_runs":[` + testRun("in_progress", "") + `]}`, statuses: noStatuses,
			pending: []string{"test"}, reported: 1},
		{name: "green", rules: `[]`, runs: `{"check_runs":[` + testRun("completed", "success") + `]}`, statuses: noStatuses, reported: 1},
		{name: "every check counts with no rules", rules: `[]`, runs: `{"check_runs":[` + testRun("completed", "success") + `,` + lint + `]}`,
			statuses: noStatuses, failed: []string{"lint"}, reported: 2},
		// a failing check the rules do not require is still a failure.
		{name: "a check the rules do not require counts", rules: requireTest, runs: `{"check_runs":[` + testRun("completed", "success") + `,` + lint + `]}`,
			statuses: noStatuses, failed: []string{"lint"}, reported: 2,
			results: []CheckResult{{Name: "test", Result: ResultPassed}, {Name: "lint", Result: ResultFailed}}},
		{name: "an ignored check does not count", rules: requireTest, runs: `{"check_runs":[` + testRun("completed", "success") + `,` + lint + `]}`,
			statuses: noStatuses, ignore: []string{"lint"}, reported: 1,
			results: []CheckResult{{Name: "test", Result: ResultPassed}, {Name: "lint", Result: ResultFailed, Ignored: true}}},
		{name: "an ignored check matches by workflow / job", rules: `[]`, runs: `{"check_runs":[` + lint + `]}`,
			statuses: noStatuses, ignore: []string{"Swagger / lint"}},
		{name: "a running check the rules do not require holds the verdict", rules: requireTest,
			runs:     `{"check_runs":[` + testRun("completed", "success") + `,{"id":8,"name":"lint","status":"queued","app":{"slug":"github-actions"}}]}`,
			statuses: noStatuses, pending: []string{"lint"}, reported: 2},
		{name: "a required check not reported yet waits", rules: requireTest, runs: `{"check_runs":[` + lint + `]}`,
			statuses: noStatuses, pending: []string{"test"}, failed: []string{"lint"}, reported: 1,
			results: []CheckResult{{Name: "lint", Result: ResultFailed}, {Name: "test", Result: ResultPending}}},
		{name: "a failing status", rules: `[]`, runs: `{"check_runs":[]}`, failed: []string{"ci/jenkins"}, reported: 1,
			statuses: `{"statuses":[{"context":"ci/jenkins","state":"failure"}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			setCI(t, dir, tt.rules, tt.runs, tt.statuses)
			put(t, dir, filesFile, ok(`[{"filename":"a.go"}]`))
			put(t, dir, "api-GET-repos_o_r_actions_jobs_8_logs.http", ok("lint failed"))
			st, err := c.CIStatus(context.Background(), 5, tt.ignore)
			if err != nil {
				t.Fatalf("CIStatus: %v", err)
			}
			if tt.results != nil && !slices.Equal(st.Checks, tt.results) {
				t.Errorf("Checks = %+v, want %+v", st.Checks, tt.results)
			}
			var failed []string
			for _, f := range st.Failed {
				failed = append(failed, f.Name)
			}
			if st.HeadSHA != "h1" || !slices.Equal(st.Pending, tt.pending) || !slices.Equal(failed, tt.failed) || st.Reported != tt.reported {
				t.Errorf("CIStatus = %+v, want pending %v failed %v reported %d", st, tt.pending, tt.failed, tt.reported)
			}
		})
	}
}

func TestCIStatusReadsTheFailedJobsLogAndTheChangedFiles(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}},`+
		`{"id":9,"name":"deploy","status":"completed","conclusion":"failure","app":{"slug":"vercel"}}]}`, noStatuses)
	var log strings.Builder
	for i := range 100 {
		log.WriteString("2026-11-27T10:00:00.1234567Z line ")
		log.WriteString(strings.Repeat("x", i%3))
		log.WriteString("\n")
	}
	log.WriteString("2026-11-27T10:00:01.0000000Z     a_test.go:12: want 1, got 2\n")
	put(t, dir, jobLog, ok(log.String()))
	put(t, dir, filesFile, ok(`[{"filename":"internal/a.go"},{"filename":"internal/a_test.go"}]`))

	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 2 {
		t.Fatalf("Failed = %+v, want test and deploy", st.Failed)
	}
	test, deploy := st.Failed[0], st.Failed[1]
	if test.JobID != 7 || !strings.HasSuffix(test.Log, "a_test.go:12: want 1, got 2") || strings.Contains(test.Log, "2026-11-27T") {
		t.Errorf("test = %+v, want job 7 with the log's end, timestamps dropped", test)
	}
	// A log with no step or failure marked keeps its end, and one line
	// saying which lines were cut.
	if n := strings.Count(test.Log, "\n") + 1; n > stepLines+1 || !strings.HasPrefix(test.Log, "[afm cut lines 1 to 21 ") {
		t.Errorf("log has %d lines, want at most %d after a note of the lines cut:\n%s", n, stepLines+1, test.Log)
	}
	if deploy.JobID != 0 || deploy.Log != "" {
		t.Errorf("deploy = %+v, want no job and no log: it is not GitHub Actions", deploy)
	}
	if !slices.Equal(st.Changed, []string{"internal/a.go", "internal/a_test.go"}) {
		t.Errorf("Changed = %v", st.Changed)
	}
}

func TestCIStatusWithALogThatCannotBeRead(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}]}`, noStatuses)
	put(t, dir, filesFile, ok(`[]`))
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 1 || !strings.Contains(st.Failed[0].Log, "could not be read") {
		t.Errorf("Failed = %+v, want the check with a note that its log could not be read", st.Failed)
	}
}

// a job's log is read on demand, its end only, and one that
// cannot be read says so in its place.
func TestJobLog(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, jobLog, ok("2026-12-09T10:00:00.0000000Z setup\n2026-12-09T10:00:01.0000000Z REVIEW-FINDINGS: keep one Fix section\n"))
	if got := c.JobLog(context.Background(), 7); got != "setup\nREVIEW-FINDINGS: keep one Fix section" {
		t.Errorf("JobLog = %q", got)
	}
	if got := c.JobLog(context.Background(), 8); !IsUnreadLog(got) {
		t.Errorf("JobLog of a log that cannot be read = %q, want a note saying so", got)
	}
}

// A passed check carries when it ran, so a criterion on how long a CI job
// may take is checked against it.
func TestCIStatusTimesEveryCheck(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"test","status":"completed","conclusion":"success",`+
		`"started_at":"2026-12-05T09:00:00Z","completed_at":"2026-12-05T09:03:30Z"}]}`, noStatuses)
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Checks) != 1 || st.Checks[0].Completed.Sub(st.Checks[0].Started).String() != "3m30s" {
		t.Errorf("Checks = %+v, want test timed at 3m30s", st.Checks)
	}
}

func TestCIStatusWithNoRulesEndpoint(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":7,"name":"test","status":"completed","conclusion":"success"}]}`, noStatuses)
	if err := os.Remove(filepath.Join(dir, rulesFile)); err != nil {
		t.Fatal(err)
	}
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil || st.Reported != 1 {
		t.Errorf("CIStatus = %+v, %v; want every check counted when the branch has no rules", st, err)
	}
}

// A private repository on GitHub's free plan answers the rules call 403: every check then counts, and the status says why.
func TestCIStatusWithRulesNotReadable(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	failing := `{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}`
	setCI(t, dir, `[]`, `{"check_runs":[`+failing+`,{"id":8,"name":"lint","status":"completed","conclusion":"success"}]}`, noStatuses)
	put(t, dir, rulesFile, "HTTP/2.0 403 Forbidden\n\n"+`{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`)
	put(t, dir, filesFile, ok(`[]`))
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v, want the 403 taken as rules not readable", err)
	}
	if st.Reported != 2 || len(st.Failed) != 1 || st.Failed[0].Name != "test" {
		t.Errorf("CIStatus = %+v, want both checks counted and test failed", st)
	}
	if !strings.Contains(st.RulesUnreadable, "Upgrade to GitHub Pro") {
		t.Errorf("RulesUnreadable = %q, want GitHub's reason", st.RulesUnreadable)
	}
}

func TestCIStatusWithRulesRateLimitedIsAnError(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[]}`, noStatuses)
	put(t, dir, rulesFile, "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 0\n\n"+`{"message":"API rate limit exceeded"}`)
	if _, err := c.CIStatus(context.Background(), 5, nil); !errors.Is(err, ErrRateLimited) {
		t.Errorf("CIStatus err = %v, want a rate limit, not rules not readable", err)
	}
}

func TestChangedFilesPages(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	var page strings.Builder
	page.WriteString("[")
	for i := range 100 {
		if i > 0 {
			page.WriteString(",")
		}
		page.WriteString(`{"filename":"f` + strings.Repeat("x", i) + `"}`)
	}
	page.WriteString("]")
	put(t, dir, filesFile, ok(page.String()))
	put(t, dir, "api-GET-repos_o_r_pulls_5_files_per_page_100_page_2.http", ok(`[{"filename":"last.go"}]`))
	files, err := c.changedFiles(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 101 || files[100] != "last.go" {
		t.Errorf("changedFiles read %d files, want 101 ending in last.go", len(files))
	}
}

// A shape seen in practice: the summary job's log only says a shard failed. With the
// shards ignored, the summary is the one failed check, and the shards that
// failed in its workflow run bring their logs with it.
func TestCIStatusBringsTheLogsOfTheOtherFailedJobsInTheSameRun(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	run := func(id int64, name, conclusion string, suite int) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"status":"completed","conclusion":%q,"app":{"slug":"github-actions"},"check_suite":{"id":%d}}`,
			id, name, conclusion, suite)
	}
	requireSummary := `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"Integration Tests"}]}}]`
	setCI(t, dir, requireSummary, `{"check_runs":[`+strings.Join([]string{
		run(20, "Integration Tests", "failure", 100),
		run(21, "Integration Shard 1", "success", 100),
		run(23, "Integration Shard 3", "failure", 100),
		run(24, "Integration Shard 4", "cancelled", 100),
		run(30, "lint", "failure", 200), // another workflow run
	}, ",")+`]}`, noStatuses)
	put(t, dir, "api-GET-repos_o_r_actions_jobs_20_logs.http", ok("An integration shard did not succeed\n"))
	put(t, dir, "api-GET-repos_o_r_actions_jobs_23_logs.http", ok(strings.Repeat("noise\n", 2000)+"--- FAIL: TestX\n    x_test.go:9: boom\n"))
	put(t, dir, "api-GET-repos_o_r_actions_jobs_24_logs.http", ok(strings.Repeat("y", 9000)+"\n"))
	put(t, dir, filesFile, ok(`[{"filename":"x.go"}]`))

	ignore := []string{"Integration Shard 1", "Integration Shard 3", "Integration Shard 4", "lint"}
	st, err := c.CIStatus(context.Background(), 5, ignore)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 1 || st.Failed[0].Name != "Integration Tests" {
		t.Fatalf("Failed = %+v, want only the summary", st.Failed)
	}
	rel := st.Failed[0].Related
	var names []string
	total := 0
	for _, j := range rel {
		names = append(names, j.Name)
		total += len(j.Log)
	}
	if !slices.Equal(names, []string{"Integration Shard 3", "Integration Shard 4"}) {
		t.Fatalf("Related = %v, want the failed shards of the same run, not lint", names)
	}
	if rel[0].JobID != 23 || !strings.HasSuffix(rel[0].Log, "x_test.go:9: boom") {
		t.Errorf("shard 3 = %+v, want job 23 with the end of its log", rel[0])
	}
	if total > relatedBytes {
		t.Errorf("related logs are %d bytes, want at most %d in total", total, relatedBytes)
	}
}

// The failed checks of one workflow run do not carry each other's logs
// again, and an ignored job is sent once, under the first failed check of
// its run: the logs stay cut to a set size in total, however many jobs
// failed.
func TestCIStatusSendsEachRelatedLogOnce(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	var runs []string
	for i := range 6 {
		runs = append(runs, fmt.Sprintf(`{"id":%d,"name":"job %d","status":"completed","conclusion":"failure","app":{"slug":"github-actions"},"check_suite":{"id":100}}`, 40+i, i))
		put(t, dir, fmt.Sprintf("api-GET-repos_o_r_actions_jobs_%d_logs.http", 40+i), ok(strings.Repeat("z", 9000)+"\n"))
	}
	required := `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"job 0"},{"context":"job 1"}]}}]`
	setCI(t, dir, required, `{"check_runs":[`+strings.Join(runs, ",")+`]}`, noStatuses)
	put(t, dir, filesFile, ok(`[]`))

	st, err := c.CIStatus(context.Background(), 5, []string{"job 2", "job 3", "job 4", "job 5"})
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 2 {
		t.Fatalf("Failed = %+v, want job 0 and job 1", st.Failed)
	}
	var first []string
	for _, j := range st.Failed[0].Related {
		first = append(first, j.Name)
	}
	if want := []string{"job 2", "job 3", "job 4", "job 5"}; !slices.Equal(first, want) {
		t.Errorf("job 0's related = %v, want %v: not job 1, which is a failed check itself", first, want)
	}
	if got := st.Failed[1].Related; len(got) != 0 {
		t.Errorf("job 1's related = %+v, want none: job 0 already carries them", got)
	}
	total := 0
	for _, f := range st.Failed {
		for _, j := range f.Related {
			total += len(j.Log)
		}
	}
	if total > relatedBytes {
		t.Errorf("related logs are %d bytes in all, want at most %d", total, relatedBytes)
	}
}

func TestRerun(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-POST-repos_o_r_actions_jobs_7_rerun.http", "HTTP/2.0 201 Created\n\n{}")
	if err := c.Rerun(context.Background(), 7); err != nil {
		t.Fatalf("Rerun: %v", err)
	}
	if err := c.Rerun(context.Background(), 8); err == nil {
		t.Error("Rerun of a job GitHub does not know succeeded")
	}
	if err := c.Rerun(context.Background(), 0); err == nil {
		t.Error("Rerun of no job succeeded")
	}
}
