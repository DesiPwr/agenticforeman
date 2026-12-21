package github

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestInfraFailure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		log  string
		want string // "" when the log shows no infrastructure failure
	}{
		{"gh 502", "Run gh pr view 1799\ngh: Server Error (HTTP 502)\n##[error]Process completed with exit code 1.", "gh: Server Error (HTTP 502)"},
		{"api 503", "curl: (22) The requested URL returned error: 503 Service Unavailable", "curl: (22) The requested URL returned error: 503 Service Unavailable"},
		{"runner shutdown", "2026-12-06T10:00:00.0000000Z ##[error]The runner has received a shutdown signal. This can happen when the runner service is stopped.",
			"##[error]The runner has received a shutdown signal. This can happen when the runner service is stopped."},
		{"cancelled", "##[error]The operation was canceled.", "##[error]The operation was canceled."},
		{"network timeout", "Get \"https://proxy.golang.org/x\": dial tcp 1.2.3.4:443: i/o timeout", "Get \"https://proxy.golang.org/x\": dial tcp 1.2.3.4:443: i/o timeout"},
		{"sonar scan", "ERROR: scan failure, not a quality gate failure", "ERROR: scan failure, not a quality gate failure"},
		{"a test failure", "--- FAIL: TestA\n    a_test.go:12: want 1, got 2\nFAIL", ""},
		{"a status code in a test", "--- FAIL: TestHandler\n    handler_test.go:40: status = 500, want 200", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := InfraFailure(tt.log); got != tt.want {
				t.Errorf("InfraFailure = %q, want %q", got, tt.want)
			}
		})
	}
}

// RerunFailed reruns the failed jobs of each workflow run the jobs are in,
// as gh run rerun --failed does, once a run however many of its jobs failed.
func TestRerunFailed(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_actions_jobs_7.http", "HTTP/2.0 200 OK\n\n{\"id\": 7, \"run_id\": 55}")
	put(t, dir, "api-GET-repos_o_r_actions_jobs_8.http", "HTTP/2.0 200 OK\n\n{\"id\": 8, \"run_id\": 55}")
	put(t, dir, "api-POST-repos_o_r_actions_runs_55_rerun-failed-jobs.http", "HTTP/2.0 201 Created\n\n{}")
	if err := c.RerunFailed(context.Background(), []int64{7, 8}); err != nil {
		t.Fatalf("RerunFailed: %v", err)
	}
	var posts []string
	for _, cl := range calls(t, dir) {
		if slices.Contains(cl.Args, "POST") {
			posts = append(posts, cl.Args[len(cl.Args)-1])
		}
	}
	if !slices.Equal(posts, []string{"repos/o/r/actions/runs/55/rerun-failed-jobs"}) {
		t.Errorf("POSTs = %q, want the failed jobs rerun once", posts)
	}
	if err := c.RerunFailed(context.Background(), []int64{9}); err == nil || !strings.Contains(err.Error(), "9") {
		t.Errorf("RerunFailed of a job GitHub does not know = %v, want an error naming it", err)
	}
	if err := c.RerunFailed(context.Background(), []int64{0}); err == nil {
		t.Error("RerunFailed of a check that is no Actions job succeeded")
	}
}
