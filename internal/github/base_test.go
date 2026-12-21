package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestBranchHead(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_branches_main.http", ok(`{"name":"main","commit":{"sha":"t1"}}`))
	got, err := c.BranchHead(context.Background(), "main")
	if err != nil || got != "t1" {
		t.Fatalf("BranchHead = %q, %v; want t1", got, err)
	}
	if _, err := c.BranchHead(context.Background(), "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("BranchHead(gone) err = %v, want ErrNotFound", err)
	}
	if _, err := c.BranchHead(context.Background(), "a b"); err == nil {
		t.Error("BranchHead took a name that is not a branch name")
	}
}

func TestBehind(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_compare_t1...h1_per_page_1.http", ok(`{"status":"diverged","ahead_by":3,"behind_by":2}`))
	put(t, dir, "api-GET-repos_o_r_compare_t1...h2_per_page_1.http", ok(`{"status":"ahead","ahead_by":3,"behind_by":0}`))
	ctx := context.Background()
	if n, err := c.Behind(ctx, "t1", "h1"); err != nil || n != 2 {
		t.Errorf("Behind(t1, h1) = %d, %v; want 2", n, err)
	}
	if n, err := c.Behind(ctx, "t1", "h2"); err != nil || n != 0 {
		t.Errorf("Behind(t1, h2) = %d, %v; want 0", n, err)
	}
	if _, err := c.Behind(ctx, "t1", "h9"); err == nil {
		t.Error("Behind of an unknown commit succeeded")
	}
}

func TestUpdateBranch(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-PUT-repos_o_r_pulls_5_update-branch.http", "HTTP/2.0 202 Accepted\n\n"+`{"message":"Updating pull request branch."}`)
	if err := c.UpdateBranch(context.Background(), 5, "h1"); err != nil {
		t.Fatal(err)
	}
	got := calls(t, dir)
	want := []string{"api", "-i", "-X", "PUT", "-f", "expected_head_sha=h1", "repos/o/r/pulls/5/update-branch"}
	if len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Errorf("gh calls = %+v, want one with %q", got, want)
	}
	if err := c.UpdateBranch(context.Background(), 5, ""); err == nil {
		t.Error("UpdateBranch without the head it checked succeeded; the head could have moved since")
	}
	if err := c.UpdateBranch(context.Background(), 6, "h1"); err == nil {
		t.Error("UpdateBranch of a pull request GitHub refused succeeded")
	}
}

// FailedLogs reads the end of each failed Actions job's log on a commit,
// such as a red base branch's tip, so afm can say what failed.
func TestFailedLogsReadsEachFailedJobOnACommit(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, runsFile, ok(`{"check_runs":[`+
		`{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}},`+
		`{"id":8,"name":"lint","status":"completed","conclusion":"success","app":{"slug":"github-actions"}},`+
		`{"id":9,"name":"deploy","status":"completed","conclusion":"failure","app":{"slug":"vercel"}}]}`))
	put(t, dir, statusFile, ok(noStatuses))
	put(t, dir, jobLog, ok("2026-12-05T10:00:00.0000000Z --- FAIL: TestOrbitHoldsNoCardNumber\n"))

	got, err := c.FailedLogs(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "test" || got[0].Log != "--- FAIL: TestOrbitHoldsNoCardNumber" || got[1].Name != "deploy" || got[1].Log != "" {
		t.Errorf("FailedLogs = %+v, want test with its log's end and deploy with none (not Actions)", got)
	}
	if _, err := c.FailedLogs(context.Background(), "h9"); err == nil {
		t.Error("FailedLogs of a commit GitHub cannot read succeeded")
	}
}

// A red base's log whose last lines are the runner's cleanup is quoted at
// its failures, not its end, however far up they are.
func TestFailedLogsQuotesTheFailuresNotTheCleanup(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, runsFile, ok(`{"check_runs":[{"id":7,"name":"test","status":"completed","conclusion":"failure","app":{"slug":"github-actions"}}]}`))
	put(t, dir, statusFile, ok(noStatuses))
	put(t, dir, jobLog, ok(cleanupLog))

	got, err := c.FailedLogs(context.Background(), "h1")
	if err != nil || len(got) != 1 {
		t.Fatalf("FailedLogs = %+v, %v; want the test job", got, err)
	}
	for _, want := range []string{"--- FAIL: TestConsumersWithOpenPullRequestsGoBackToBuildingOnV2 (30.00s)", "timed out after 30s waiting for building",
		"FAIL\tgithub.com/o/r/internal/app", "##[error]Process completed with exit code 1."} {
		if !strings.Contains(got[0].Log, want) {
			t.Errorf("log lacks %q:\n%s", want, got[0].Log)
		}
	}
	if strings.Contains(got[0].Log, "Cleaning up orphan processes") {
		t.Errorf("log quotes the cleanup after the failures:\n%s", got[0].Log)
	}
}

func TestFailureLines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, log string
		want      []string // each in the lines, in this order
	}{
		{name: "cleanup tail", log: cleanupLog, want: []string{"--- FAIL: TestConsumers", "timed out after 30s", "FAIL\tgithub.com/o/r/internal/app"}},
		{name: "panic", log: "ok  \ta\t1s\npanic: test timed out after 30s\n\trunning tests:\n\t\tTestSlow (30s)\n",
			want: []string{"panic: test timed out", "TestSlow (30s)"}},
		{name: "race", log: "x\n==================\nWARNING: DATA RACE\nWrite at 0x1 by goroutine 7:\n", want: []string{"WARNING: DATA RACE", "Write at"}},
		{name: "actions error", log: "a\nb\n##[error]Process completed with exit code 2.\n", want: []string{"##[error]Process completed"}},
		{name: "timestamps", log: "2026-12-05T10:00:00.0000000Z --- FAIL: TestX\n", want: []string{"--- FAIL: TestX"}},
		{name: "no failure", log: "ok  \ta\t1s\nPost job cleanup.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := FailureLines(tt.log)
			if (len(tt.want) == 0) != (len(got) == 0) {
				t.Fatalf("FailureLines = %q, want lines for %q", got, tt.want)
			}
			text := strings.Join(got, "\n")
			at := 0
			for _, w := range tt.want {
				i := strings.Index(text[at:], w)
				if i < 0 {
					t.Fatalf("FailureLines lacks %q after offset %d:\n%s", w, at, text)
				}
				at += i
			}
		})
	}
}

// cleanupLog is a Go test job's log as Actions keeps it: the failure well
// above the end, which is the runner's own cleanup.
var cleanupLog = func() string {
	const stamp = "2026-12-05T10:00:00.0000000Z "
	var b strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "%sok  \tgithub.com/o/r/internal/p%d\t0.5s\n", stamp, i)
	}
	for _, l := range []string{"--- FAIL: TestConsumersWithOpenPullRequestsGoBackToBuildingOnV2 (30.00s)",
		"    contracts_test.go:88: timed out after 30s waiting for building", "FAIL", "FAIL\tgithub.com/o/r/internal/app\t31.2s"} {
		b.WriteString(stamp + l + "\n")
	}
	for i := range 20 {
		fmt.Fprintf(&b, "%sok  \tgithub.com/o/r/internal/q%d\t0.5s\n", stamp, i)
	}
	b.WriteString(stamp + "##[error]Process completed with exit code 1.\n")
	for _, l := range []string{"Post job cleanup.", "[command]/usr/bin/git version", "git version 2.47.1",
		"[command]/usr/bin/git config --local --name-only --get-regexp core.sshCommand",
		"[command]/usr/bin/git config --local --unset-all http.https://github.com/.extraheader", "Cleaning up orphan processes"} {
		for range 6 {
			b.WriteString(stamp + l + "\n")
		}
	}
	return b.String()
}()
