package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// runsFileH1 is the fake's answer to the workflow runs on h1.
const runsFileH1 = "api-GET-repos_o_r_actions_runs_head_sha_h1_per_page_100.http"

// TestBaseChecks: on a base commit only runs a push or a merge queue
// started count; a person's manual run, a schedule or a dispatch from
// elsewhere makes it neither red nor running.
func TestBaseChecks(t *testing.T) {
	t.Parallel()
	runs := `{"workflow_runs":[{"event":"push","check_suite_id":1},{"event":"workflow_dispatch","check_suite_id":2},` +
		`{"event":"schedule","check_suite_id":3},{"event":"repository_dispatch","check_suite_id":4},{"event":"merge_group","check_suite_id":5}]}`
	run := func(id int, name, status, conclusion string, suite int, started string) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%q,"started_at":%q,"app":{"slug":"github-actions"},"check_suite":{"id":%d}}`,
			id, name, status, conclusion, started, suite)
	}
	body := func(rs ...string) string { return `{"check_runs":[` + strings.Join(rs, ",") + `]}` }
	const pushed, manual = "2026-12-11T10:00:00Z", "2026-12-16T12:31:00Z"
	tests := []struct {
		name            string
		body            string
		passed, running bool
		failed, ignored []string
	}{
		{name: "push passed, a manual deploy failed", passed: true, ignored: []string{"Deploy to stg"},
			body: body(run(1, "test", "completed", "success", 1, pushed), run(2, "Deploy to stg", "completed", "failure", 2, manual))},
		{name: "push failed", failed: []string{"test"}, ignored: []string{"Deploy to stg"},
			body: body(run(1, "test", "completed", "failure", 1, pushed), run(2, "Deploy to stg", "completed", "success", 2, manual))},
		{name: "a newer manual run of a push job failed", passed: true,
			body: body(run(1, "deploy", "completed", "success", 1, pushed), run(2, "deploy", "completed", "failure", 2, manual))},
		{name: "a schedule and a dispatch failed, a merge queue run passed", passed: true, ignored: []string{"nightly", "sync"},
			body: body(run(1, "test", "completed", "success", 5, pushed), run(2, "nightly", "completed", "failure", 3, manual),
				run(3, "sync", "completed", "failure", 4, manual))},
		{name: "a manual run still going", passed: true, ignored: []string{"Deploy to stg"},
			body: body(run(1, "test", "completed", "success", 1, pushed), run(2, "Deploy to stg", "in_progress", "", 2, manual))},
		{name: "a run of a suite with no known event counts as today", failed: []string{"other"},
			body: body(run(1, "test", "completed", "success", 1, pushed), run(2, "other", "completed", "failure", 9, pushed))},
		{name: "a push run still going", running: true,
			body: body(run(1, "test", "in_progress", "", 1, pushed))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http", ok(tt.body))
			put(t, dir, statusFile, ok(noStatuses))
			put(t, dir, runsFileH1, ok(runs))
			got, err := c.BaseChecks(context.Background(), "h1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Passed() != tt.passed || !slices.Equal(got.Failed(), tt.failed) || (got.Pending > 0) != tt.running {
				t.Errorf("BaseChecks = %+v; want passed %v failed %v running %v", got, tt.passed, tt.failed, tt.running)
			}
			if !slices.Equal(got.Ignored, tt.ignored) {
				t.Errorf("BaseChecks ignored %v, want %v", got.Ignored, tt.ignored)
			}
		})
	}
}

// TestFailedLogsLeavesOutRunsNoPushStarted: a red base's failures are
// those of its push CI; a person's failed manual deploy on it is neither
// diagnosed nor re-run, so its log is not read.
func TestFailedLogsLeavesOutRunsNoPushStarted(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, runsFile, ok(`{"check_runs":[`+
		`{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"},"check_suite":{"id":1}},`+
		`{"id":8,"name":"Deploy to stg","status":"completed","conclusion":"failure","app":{"slug":"github-actions"},"check_suite":{"id":2}},`+
		`{"id":9,"name":"nightly","status":"completed","conclusion":"failure","app":{"slug":"github-actions"},"check_suite":{"id":3}}]}`))
	put(t, dir, statusFile, ok(noStatuses))
	put(t, dir, runsFileH1, ok(`{"workflow_runs":[{"event":"push","check_suite_id":1},{"event":"workflow_dispatch","check_suite_id":2},`+
		`{"event":"schedule","check_suite_id":3}]}`))
	put(t, dir, jobLog, ok("2026-12-05T10:00:00.0000000Z --- FAIL: TestX\n"))
	got, err := c.FailedLogs(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "test" || got[0].JobID != 7 || len(got[0].Related) != 0 {
		t.Errorf("FailedLogs = %+v, want only the push run's test job", got)
	}
}

// TestBaseChecksWithoutActions:a commit with no Actions runs is read as
// Checks reads it, without asking for its workflow runs.
func TestBaseChecksWithoutActions(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http",
		ok(`{"check_runs":[{"name":"ci","status":"completed","conclusion":"failure","app":{"slug":"circleci"}}]}`))
	put(t, dir, statusFile, ok(`{"state":"failure","statuses":[{"context":"ci/jenkins","state":"failure"}]}`))
	got, err := c.BaseChecks(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Failed(), []string{"ci", "ci/jenkins"}) {
		t.Errorf("BaseChecks = %+v, want ci and ci/jenkins failed", got)
	}
}

// TestBaseChecksRunsUnreadable: workflow runs GitHub will not show (a
// token with no Actions access, a host that has none) leave every run
// counted, as Checks counts them, rather than leaving the base unread and
// every merge into it stalled; any other error is returned.
func TestBaseChecksRunsUnreadable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, runs string // runs is the workflow runs' answer; "" for none
		wantErr    bool
	}{
		{name: "not found"},
		{name: "forbidden", runs: "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 4000\n\n" + `{"message":"Resource not accessible by integration"}`},
		{name: "a server error", runs: "HTTP/2.0 500 Internal Server Error\n\n" + `{"message":"oops"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http",
				ok(`{"check_runs":[{"id":1,"name":"Deploy to stg","status":"completed","conclusion":"failure","app":{"slug":"github-actions"},"check_suite":{"id":2}}]}`))
			put(t, dir, statusFile, ok(noStatuses))
			if tt.runs != "" {
				put(t, dir, runsFileH1, tt.runs)
			}
			got, err := c.BaseChecks(context.Background(), "h1")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("BaseChecks = %+v, want an error", got)
				}
				return
			}
			if err != nil || !slices.Equal(got.Failed(), []string{"Deploy to stg"}) || len(got.Ignored) != 0 {
				t.Errorf("BaseChecks = %+v, %v; want every run counted as Checks counts it", got, err)
			}
		})
	}
}
