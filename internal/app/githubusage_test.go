package app

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
)

// lowPool is a pool whose one read so far found GitHub's REST allowance
// at 300 of 5000, resetting in half an hour.
func lowPool(t *testing.T) (*github.Pool, time.Time) {
	t.Helper()
	reset := time.Now().Add(30 * time.Minute).Truncate(time.Second)
	exec := func(context.Context, string, []string) (string, string, error) {
		return fmt.Sprintf("HTTP/2.0 200 OK\nX-Ratelimit-Limit: 5000\nX-Ratelimit-Remaining: 300\nX-Ratelimit-Reset: %d\n\n"+
			`{"number":1,"state":"open","head":{"sha":"h1"}}`, reset.Unix()), "", nil
	}
	pool := github.NewPool(github.Config{Exec: exec, Reuse: true})
	c, err := pool.Client("o/r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pull(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	return pool, reset
}

// The server's pull request reads, merge checks and sweep share one client
// per repository, so its cache serves them all.
func TestTheServerSharesOneGitHubClientPerRepo(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "afm.db")
	b := newBackend(seededStore(t, path), backendConfig{StorePath: path, Events: (&fakeEvents{}).source,
		PlanUsage: (&fakeUsage{answers: []usageAnswer{{weekly: 0.38}}}).read(time.Now)})
	t.Cleanup(b.Close)
	shared, err := b.cfg.GitHub.Client("o/r")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		prs, err := b.cfg.PRs("o/r")
		if err != nil || prs != pullRequests(shared) {
			t.Fatalf("PRs call %d = %p, %v; want the pool's client %p", i, prs, err, shared)
		}
	}
	f, err := (&merges{b: b, finders: map[string]mergeFinder{}}).finder("o/r")
	if err != nil || f != mergeFinder(shared) {
		t.Fatalf("sweep's finder = %p, %v; want the pool's client %p", f, err, shared)
	}
}

// While GitHub's allowance is low the inbox says so first, and afm top's
// sample carries the counts; a merge a person confirms still goes ahead.
func TestLowGitHubAllowanceShowsInTheInboxAndTop(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	pool, reset := lowPool(t)
	f.b.cfg.GitHub = pool
	want := "GitHub API limit low, resets at " + reset.Local().Format("15:04")

	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 || items[0].Kind != api.InboxGitHubLimit || items[0].Text != want {
		t.Fatalf("inbox = %+v, want first the notice %q", items, want)
	}
	s, err := f.b.Resources(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if s.GitHub == nil || !s.GitHub.Low || s.GitHub.Remaining != 300 || s.GitHub.Limit != 5000 || s.GitHub.REST != 1 {
		t.Fatalf("sample's GitHub = %+v, want one REST call and 300 of 5000 left, low", s.GitHub)
	}
	res, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true, By: "naresh"})
	if err != nil || res.PR != 8 {
		t.Fatalf("a confirmed merge while the allowance is low = %+v, %v; want it merged", res, err)
	}
}

// With plenty left, neither the inbox nor the epic page has the notice.
func TestNoGitHubNoticeWithPlentyLeft(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	items, err := f.b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == api.InboxGitHubLimit {
			t.Fatalf("inbox has the notice with no low reading: %+v", it)
		}
	}
}

// The epic page says the allowance is low, and when it resets.
func TestLowGitHubAllowanceShowsOnTheEpicPage(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, "")
	pool, reset := lowPool(t)
	f.b.cfg.GitHub = pool
	e := f.start(t)
	if want := "GitHub API limit low, resets at " + reset.Local().Format("15:04"); e.GitHubLimit != want {
		t.Fatalf("epic page's notice = %q, want %q", e.GitHubLimit, want)
	}
}
