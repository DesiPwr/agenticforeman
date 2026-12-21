package github

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"
)

const (
	pullOpen   = `{"number":5,"state":"open","merged":false,"html_url":"u5","head":{"sha":"h1"}}`
	pullMerged = `{"number":5,"state":"closed","merged":true,"html_url":"u5","head":{"sha":"h1"},"merge_commit_sha":"m1"}`
	noReviews  = `[]`
	approved   = `[{"user":{"login":"ci"},"state":"APPROVED"}]`
	running    = `{"check_runs":[{"name":"test","status":"in_progress","conclusion":null}]}`
	green      = `{"check_runs":[{"name":"test","status":"completed","conclusion":"success"}]}`
)

// etagged answers with an ETag naming the body, so an unchanged body is 304.
func etagged(body string) string {
	return "HTTP/2.0 200 OK\nEtag: \"" + strconv.Itoa(len(body)) + body[:min(8, len(body))] + "\"\n\n" + body
}

func setPR(t *testing.T, dir, pull, reviews, checks string) {
	t.Helper()
	put(t, dir, "api-GET-repos_o_r_pulls_5.http", etagged(pull))
	put(t, dir, "api-GET-repos_o_r_pulls_5_reviews_per_page_100.http", etagged(reviews))
	put(t, dir, "api-GET-repos_o_r_commits_h1_check-runs_per_page_100.http", etagged(checks))
	put(t, dir, statusFile, etagged(noStatuses))
}

func kinds(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind+" "+e.Subject)
	}
	return out
}

func TestPollEmitsEachChangeOnce(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	src := NewSource(c)
	ctx := context.Background()
	w := []Watch{{Key: "DEV-1", PR: 5}}
	steps := []struct {
		name                  string
		pull, reviews, checks string
		want                  []string
	}{
		{name: "nothing yet", pull: pullOpen, reviews: noReviews, checks: running},
		{name: "unchanged", pull: pullOpen, reviews: noReviews, checks: running},
		{name: "approved", pull: pullOpen, reviews: approved, checks: running, want: []string{EventApproved + " DEV-1"}},
		{name: "checks complete", pull: pullOpen, reviews: approved, checks: green, want: []string{EventChecksCompleted + " DEV-1"}},
		{name: "still approved and green", pull: pullOpen, reviews: approved, checks: green},
		{name: "merged", pull: pullMerged, reviews: approved, checks: green, want: []string{EventMerged + " DEV-1"}},
		{name: "merged stays merged", pull: pullMerged, reviews: approved, checks: green},
	}
	for _, s := range steps {
		setPR(t, dir, s.pull, s.reviews, s.checks)
		got, err := src.Poll(ctx, w)
		if err != nil {
			t.Fatalf("%s: Poll: %v", s.name, err)
		}
		if !slices.Equal(kinds(got), s.want) {
			t.Errorf("%s: events = %q, want %q", s.name, kinds(got), s.want)
		}
	}
}

func TestPollBodies(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setPR(t, dir, pullOpen, approved,
		`{"check_runs":[{"name":"test","status":"completed","conclusion":"success"},{"name":"lint","status":"completed","conclusion":"failure"}]}`)
	got, err := NewSource(c).Poll(context.Background(), []Watch{{Key: "DEV-1", PR: 5}})
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{
		{Kind: EventApproved, Subject: "DEV-1", Body: "pull request 5 approved by ci"},
		{Kind: EventChecksCompleted, Subject: "DEV-1", Body: "checks on pull request 5 (h1) failed: lint"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("events = %+v\nwant %+v", got, want)
	}
}

func TestPollStopsAtARateLimit(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_pulls_5.http", "HTTP/2.0 429 Too Many Requests\nRetry-After: 30\n\n{}")
	_, err := NewSource(c).Poll(context.Background(), []Watch{{Key: "DEV-1", PR: 5}, {Key: "DEV-2", PR: 6}})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("Poll err = %v, want ErrRateLimited", err)
	}
	if n := len(calls(t, dir)); n != 1 {
		t.Errorf("gh calls = %d, want 1: a limited poll must not go on to the next pull request", n)
	}
}

// fakeSink records events and cancels the run after enough polls.
type fakeSink struct{ got []Event }

func (f *fakeSink) Emit(_ context.Context, e Event) error {
	f.got = append(f.got, e)
	return nil
}

func TestRunWaitsOneIntervalAndBacksOffOnRateLimit(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setPR(t, dir, pullOpen, noReviews, running)
	src := NewSource(c)
	sink := &fakeSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var waits []time.Duration
	polls := 0
	sleep := func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		polls++
		switch polls {
		case 1: // a person approves during the first interval
			setPR(t, dir, pullOpen, approved, running)
		case 2: // then GitHub limits us twice
			put(t, dir, "api-GET-repos_o_r_pulls_5.http", "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 0\n\n{}")
		case 4:
			cancel()
		}
		return ctx.Err()
	}
	err := src.Run(ctx, RunConfig{Interval: time.Minute, MaxBackoff: 10 * time.Minute, Sleep: sleep},
		func(context.Context) ([]Watch, error) { return []Watch{{Key: "DEV-1", PR: 5}}, nil }, sink)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run err = %v, want context.Canceled", err)
	}
	if !slices.Equal(kinds(sink.got), []string{EventApproved + " DEV-1"}) {
		t.Errorf("events = %q, want the approval from the second poll", kinds(sink.got))
	}
	// One interval, one interval, then a limit with no hint: the 1 minute
	// default doubled to 2, then 4. Never zero.
	want := []time.Duration{time.Minute, time.Minute, 2 * time.Minute, 4 * time.Minute}
	if !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		retry   time.Duration
		limited int
		want    time.Duration
	}{
		{retry: 0, limited: 0, want: time.Minute},
		{retry: 30 * time.Second, limited: 1, want: 2 * time.Minute},   // longer than the interval at once
		{retry: 5 * time.Minute, limited: 1, want: 5 * time.Minute},    // GitHub's own wait when longer
		{retry: time.Minute, limited: 3, want: 8 * time.Minute},        // doubling
		{retry: time.Minute, limited: 10, want: 10 * time.Minute},      // capped
		{retry: 30 * time.Minute, limited: 10, want: 30 * time.Minute}, // but never under GitHub's wait
	}
	cfg := RunConfig{Interval: time.Minute, MaxBackoff: 10 * time.Minute}
	for _, tt := range tests {
		if got := cfg.next(tt.retry, tt.limited); got != tt.want {
			t.Errorf("next(%v, %d) = %v, want %v", tt.retry, tt.limited, got, tt.want)
		}
	}
}
