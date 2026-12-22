package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// shardGitHub fakes GitHub for a head with more checks than one page: the
// first head's only failure is a shard the branch rules do not require, on
// the second page. Once the builder has had its fix round, the head is h2
// and green.
func shardGitHub(t *testing.T, fixed func() bool) *github.Client {
	t.Helper()
	exec := func(_ context.Context, _ string, args []string) (string, string, error) {
		path := args[len(args)-1]
		head, conclusion := "h1", "failure"
		if fixed() {
			head, conclusion = "h2", "success"
		}
		body := ""
		switch {
		case strings.HasSuffix(path, "/files?per_page=100&page=1"):
			body = `[{"filename":"internal/a.go"}]`
		case strings.Contains(path, "/pulls/"):
			body = `{"state":"open","html_url":"u","head":{"sha":"` + head + `"},"base":{"ref":"main"}}`
		case strings.Contains(path, "/rules/"):
			body = `[]`
		case strings.HasSuffix(path, "/check-runs?per_page=100"):
			runs := make([]string, 100)
			for i := range runs {
				runs[i] = fmt.Sprintf(`{"id":%d,"name":"unit %d","status":"completed","conclusion":"success"}`, 100+i, i)
			}
			body = `{"check_runs":[` + strings.Join(runs, ",") + `]}`
		case strings.HasSuffix(path, "/check-runs?per_page=100&page=2"):
			body = `{"check_runs":[{"id":7,"name":"integration shard 2","status":"completed","conclusion":"` + conclusion +
				`","app":{"slug":"github-actions"}}]}`
		case strings.Contains(path, "/status?"):
			body = `{"statuses":[]}`
		case strings.HasSuffix(path, "/jobs/7/logs"):
			body = "internal/a.go:12: want 1, got 2\n"
		default:
			return "HTTP/2.0 404 Not Found\n\n{\"message\":\"Not Found\"}", "", errors.New("gh: HTTP 404")
		}
		return "HTTP/2.0 200 OK\n\n" + body, "", nil
	}
	c, err := github.New(github.Config{Repo: "o/r", Exec: exec})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A failed check the rules do not require keeps the pull request from
// passing CI and starts a fix round naming it, however many checks the head
// has.
func TestAFailedShardBeyondTheFirstPageGetsAFixRoundNamingIt(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedOn("unused"))
	s.d.CI = shardGitHub(t, func() bool { return len(r.resumes()) > 0 })
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "integration shard 2") {
		t.Fatalf("fix prompts = %q, want one naming the failed shard", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
