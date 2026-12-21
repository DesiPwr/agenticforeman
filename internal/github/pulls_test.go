package github

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeCalls reads the recorded gh calls, failing when gh never ran.
func fakeCalls(dir string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, "calls.jsonl")) //nolint:wrapcheck // test helper
}

func ok(body string) string { return "HTTP/2.0 200 OK\nEtag: \"e1\"\n\n" + body }

func TestPull(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		want Pull
	}{
		{name: "open", body: `{"number":5,"state":"open","merged":false,"html_url":"u5","head":{"sha":"h1"},"merge_commit_sha":"test-merge",` +
			`"title":"feat(ui): merges (DEV-1)","mergeable_state":"behind","user":{"login":"afm-bot"},"body":"## Summary\n\nDone."}`,
			want: Pull{Number: 5, State: Open, HeadSHA: "h1", URL: "u5", Title: "feat(ui): merges (DEV-1)", MergeState: "behind", Author: "afm-bot",
				Body: "## Summary\n\nDone."}},
		{name: "merged", body: `{"number":5,"state":"closed","merged":true,"html_url":"u5","head":{"sha":"h1"},"merge_commit_sha":"m1"}`,
			want: Pull{Number: 5, State: Merged, HeadSHA: "h1", URL: "u5", MergeCommit: "m1"}},
		{name: "closed", body: `{"number":5,"state":"closed","merged":false,"html_url":"u5","head":{"sha":"h1"}}`,
			want: Pull{Number: 5, State: Closed, HeadSHA: "h1", URL: "u5"}},
		{name: "draft", body: `{"number":5,"state":"open","merged":false,"draft":true,"html_url":"u5","head":{"sha":"h1"},"mergeable_state":"draft"}`,
			want: Pull{Number: 5, State: Open, HeadSHA: "h1", URL: "u5", MergeState: "draft", Draft: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_pulls_5.http", ok(tt.body))
			got, err := c.Pull(context.Background(), 5)
			if err != nil || got != tt.want {
				t.Errorf("Pull = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
	c, _ := fakeClient(t)
	if _, err := c.Pull(context.Background(), 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("Pull(9) err = %v, want ErrNotFound", err)
	}
}

func TestReviewsTakeEachReviewersLatest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		body      string
		approved  bool
		blocking  []string
		dismissed []string
	}{
		{name: "none", body: `[]`},
		{name: "approved", body: `[{"user":{"login":"ci"},"state":"APPROVED"}]`, approved: true},
		{name: "approval after changes requested", approved: true,
			body: `[{"user":{"login":"ci"},"state":"CHANGES_REQUESTED"},{"user":{"login":"ci"},"state":"APPROVED"}]`},
		{name: "a comment does not undo an approval", approved: true,
			body: `[{"user":{"login":"ci"},"state":"APPROVED"},{"user":{"login":"ci"},"state":"COMMENTED"}]`},
		{name: "another reviewer still wants changes", blocking: []string{"bob"},
			body: `[{"user":{"login":"ci"},"state":"APPROVED"},{"user":{"login":"bob"},"state":"CHANGES_REQUESTED"}]`},
		{name: "a dismissed approval no longer counts", dismissed: []string{"ci"},
			body: `[{"user":{"login":"ci"},"state":"APPROVED"},{"user":{"login":"ci"},"state":"DISMISSED"}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_pulls_5_reviews_per_page_100.http", ok(tt.body))
			got, err := c.Reviews(context.Background(), 5)
			if err != nil {
				t.Fatal(err)
			}
			if got.Approved() != tt.approved || !slices.Equal(got.ChangesRequested, tt.blocking) || !slices.Equal(got.Dismissed, tt.dismissed) {
				t.Errorf("Reviews = %+v (approved %v), want approved %v, blocking %v, dismissed %v",
					got, got.Approved(), tt.approved, tt.blocking, tt.dismissed)
			}
		})
	}
}

// statusFile is the fake's answer to the commit statuses of h1.
const (
	statusFile = "api-GET-repos_o_r_commits_h1_status_per_page_100.http"
	noStatuses = `{"state":"pending","statuses":[]}`
)

func TestChecks(t *testing.T) {
	t.Parallel()
	noRuns := `{"total_count":0,"check_runs":[]}`
	oneGreen := `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success"}]}`
	tests := []struct {
		name              string
		body              string
		statuses          string // default none
		completed, passed bool
		failing           []string
		cancelled         []string // of failing, those cancelled
		failed            []string // of failing, those not cancelled
	}{
		{name: "none yet", body: noRuns},
		{name: "a status passing and no check runs", body: noRuns, completed: true, passed: true,
			statuses: `{"state":"success","statuses":[{"context":"ci/jenkins","state":"success"}]}`},
		{name: "a status still pending", body: oneGreen,
			statuses: `{"state":"pending","statuses":[{"context":"ci/jenkins","state":"pending"}]}`},
		{name: "a status failing", body: oneGreen, completed: true, failing: []string{"ci/jenkins", "ci/lint"}, failed: []string{"ci/jenkins", "ci/lint"},
			statuses: `{"state":"failure","statuses":[{"context":"ci/jenkins","state":"failure"},{"context":"ci/lint","state":"error"}]}`},
		{name: "one still running", body: `{"total_count":2,"check_runs":[{"name":"test","status":"completed","conclusion":"success"},{"name":"lint","status":"in_progress","conclusion":null}]}`},
		{name: "all green", completed: true, passed: true,
			body: `{"total_count":3,"check_runs":[{"name":"test","status":"completed","conclusion":"success"},{"name":"a","status":"completed","conclusion":"skipped"},{"name":"b","status":"completed","conclusion":"neutral"}]}`},
		{name: "one failed", completed: true, failing: []string{"lint"}, failed: []string{"lint"},
			body: `{"total_count":2,"check_runs":[{"name":"test","status":"completed","conclusion":"success"},{"name":"lint","status":"completed","conclusion":"failure"}]}`},
		{name: "only cancelled", completed: true, failing: []string{"sonar"}, cancelled: []string{"sonar"},
			body: `{"total_count":2,"check_runs":[{"name":"test","status":"completed","conclusion":"success"},{"name":"sonar","status":"completed","conclusion":"cancelled"}]}`},
		{name: "cancelled and failed", completed: true, failing: []string{"sonar", "lint", "e2e"}, cancelled: []string{"sonar"}, failed: []string{"lint", "e2e"},
			body: `{"total_count":3,"check_runs":[{"name":"sonar","status":"completed","conclusion":"cancelled"},{"name":"lint","status":"completed","conclusion":"failure"},{"name":"e2e","status":"completed","conclusion":"timed_out"}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http", ok(tt.body))
			put(t, dir, statusFile, ok(cmp.Or(tt.statuses, noStatuses)))
			got, err := c.Checks(context.Background(), "h1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Completed() != tt.completed || got.Passed() != tt.passed || !slices.Equal(got.Failing, tt.failing) {
				t.Errorf("Checks = %+v, completed %v passed %v; want %v %v failing %v",
					got, got.Completed(), got.Passed(), tt.completed, tt.passed, tt.failing)
			}
			if !slices.Equal(got.Cancelled, tt.cancelled) || !slices.Equal(got.Failed(), tt.failed) {
				t.Errorf("Checks = %+v, failed %v; want cancelled %v failed %v", got, got.Failed(), tt.cancelled, tt.failed)
			}
		})
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-PUT-repos_o_r_pulls_5_merge.http", ok(`{"sha":"m1","merged":true,"message":"Pull Request successfully merged"}`))
	sha, err := c.Merge(context.Background(), 5, "squash", "h1", "")
	if err != nil || sha != "m1" {
		t.Fatalf("Merge = %q, %v; want m1", sha, err)
	}
	got := calls(t, dir)
	want := []string{"api", "-i", "-X", "PUT", "-f", "merge_method=squash", "-f", "sha=h1", "repos/o/r/pulls/5/merge"}
	if len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Errorf("gh calls = %+v, want one with %q", got, want)
	}
}

func TestMergeWithSubject(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-PUT-repos_o_r_pulls_5_merge.http", ok(`{"sha":"m1","merged":true}`))
	if _, err := c.Merge(context.Background(), 5, "squash", "h1", "feat(ui): merges (DEV-1) (#5)"); err != nil {
		t.Fatal(err)
	}
	got := calls(t, dir)
	want := []string{"api", "-i", "-X", "PUT", "-f", "merge_method=squash", "-f", "sha=h1",
		"-f", "commit_title=feat(ui): merges (DEV-1) (#5)", "repos/o/r/pulls/5/merge"}
	if len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Errorf("gh calls = %+v, want one with %q", got, want)
	}
}

func TestMergeMethods(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, body, want string
	}{
		{"squash allowed", `{"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true}`, MethodSquash},
		{"merge commits only", `{"allow_squash_merge":false,"allow_merge_commit":true,"allow_rebase_merge":true}`, MethodMerge},
		{"rebase only", `{"allow_squash_merge":false,"allow_merge_commit":false,"allow_rebase_merge":true}`, ""},
		{"not told (no push access)", `{}`, MethodSquash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r.http", ok(tt.body))
			m, err := c.MergeMethods(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got := m.Preferred(); got != tt.want {
				t.Errorf("Preferred() = %q, want %q (%+v)", got, tt.want, m)
			}
		})
	}
}

func TestMergeRefusals(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	if _, err := c.Merge(ctx, 5, "rebase", "h1", ""); !errors.Is(err, ErrHistoryRewrite) {
		t.Errorf("Merge with rebase err = %v, want ErrHistoryRewrite", err)
	}
	if _, err := c.Merge(ctx, 5, "octopus", "h1", ""); err == nil {
		t.Error("Merge with an unknown method succeeded")
	}
	if _, err := c.Merge(ctx, 5, "squash", "", ""); err == nil {
		t.Error("Merge without the head it checked succeeded; the head could have moved since")
	}
	if _, err := fakeCalls(dir); err == nil {
		t.Error("a refused merge still ran gh")
	}
	put(t, dir, "api-PUT-repos_o_r_pulls_5_merge.http", "HTTP/2.0 409 Conflict\n\n{\"message\":\"Head branch was modified. Review and try the merge again.\"}")
	if _, err := c.Merge(ctx, 5, "merge", "h1", ""); err == nil || !strings.Contains(err.Error(), "Head branch was modified") {
		t.Errorf("Merge on a moved head err = %v, want GitHub's message", err)
	}
}

func TestMergeGitHubRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, resp, reason string
		refused            bool
	}{
		{"head moved", "HTTP/2.0 409 Conflict\n\n{\"message\":\"Head branch was modified. Review and try the merge again.\"}",
			"Head branch was modified", true},
		{"not mergeable", "HTTP/2.0 405 Method Not Allowed\n\n{\"message\":\"Pull Request is not mergeable\"}",
			"Pull Request is not mergeable", true},
		{"not merged", ok(`{"merged":false,"message":"Merge conflict"}`), "Merge conflict", true},
		{"GitHub failing", "HTTP/2.0 502 Bad Gateway\n\n{\"message\":\"Server Error\"}", "Server Error", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, "api-PUT-repos_o_r_pulls_5_merge.http", tt.resp)
			_, err := c.Merge(context.Background(), 5, "squash", "h1", "")
			if err == nil || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("Merge err = %v, want GitHub's reason %q", err, tt.reason)
			}
			if got := errors.Is(err, ErrMergeRefused); got != tt.refused {
				t.Fatalf("errors.Is(%v, ErrMergeRefused) = %v, want %v", err, got, tt.refused)
			}
		})
	}
}
