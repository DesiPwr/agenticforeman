package github

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fakeClientAt(t *testing.T, now time.Time) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := New(Config{Repo: "o/r", Bin: os.Args[0], Env: fakeEnv(dir),
		Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, dir
}

func TestGetSendsTheETagAndReusesTheBodyOn304(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	put(t, dir, "api-GET-repos_o_r_pulls_5.http", "HTTP/2.0 200 OK\nEtag: W/\"abc\"\nX-Ratelimit-Remaining: 4999\n\n{\"number\":5}")

	var v struct{ Number int }
	changed, err := c.getJSON(ctx, "repos/o/r/pulls/5", &v)
	if err != nil || !changed || v.Number != 5 {
		t.Fatalf("first get = changed %v, %+v, %v; want changed, number 5", changed, v, err)
	}
	v.Number = 0
	changed, err = c.getJSON(ctx, "repos/o/r/pulls/5", &v)
	if err != nil || changed || v.Number != 5 {
		t.Fatalf("second get = changed %v, %+v, %v; want unchanged (304) with the cached body", changed, v, err)
	}
	got := calls(t, dir)
	if len(got) != 2 {
		t.Fatalf("gh calls = %d, want 2", len(got))
	}
	if strings.Contains(strings.Join(got[0].Args, " "), "If-None-Match") {
		t.Errorf("first call sent If-None-Match with no ETag yet: %q", got[0].Args)
	}
	if !strings.Contains(strings.Join(got[1].Args, " "), `If-None-Match: W/"abc"`) {
		t.Errorf("second call args = %q, want the ETag in If-None-Match", got[1].Args)
	}
}

// Each push makes new check paths, so the cache must not grow with them.
// The path least recently asked for goes first.
func TestTheETagCacheIsBounded(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	c.cacheMax = 2
	ctx := context.Background()
	for _, p := range []string{"a", "b", "c"} {
		put(t, dir, "api-GET-"+p+".http", "HTTP/2.0 200 OK\nEtag: \""+p+"\"\n\n{}")
	}
	var v any
	for _, p := range []string{"a", "b", "a", "c"} {
		if _, err := c.getJSON(ctx, p, &v); err != nil {
			t.Fatalf("get %s: %v", p, err)
		}
	}
	if len(c.cache) != 2 {
		t.Fatalf("cache holds %d entries, want at most 2", len(c.cache))
	}
	for p, want := range map[string]bool{"a": true, "b": false, "c": true} {
		if _, ok := c.cache[p]; ok != want {
			t.Errorf("%s cached = %v, want %v", p, ok, want)
		}
	}
}

func TestA304WithNothingCachedIsAnError(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-x.http", "HTTP/2.0 304 Not Modified\nEtag: \"e\"\n\n")
	var v any
	_, err := c.getJSON(context.Background(), "x", &v)
	if err == nil || !strings.Contains(err.Error(), "304") || strings.Contains(err.Error(), "decode") {
		t.Fatalf("err = %v, want one saying GitHub answered 304 with nothing cached", err)
	}
	if _, ok := c.cache["x"]; ok {
		t.Error("the empty 304 body was cached")
	}
}

func TestGetErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		resp      string // empty: no file, so 404
		rateLimit time.Duration
		notFound  bool
	}{
		{name: "missing", notFound: true},
		{name: "primary limit waits for the reset", rateLimit: 90 * time.Second,
			resp: "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 0\nX-Ratelimit-Reset: " +
				itoa(now.Add(90*time.Second).Unix()) + "\n\n{\"message\":\"API rate limit exceeded\"}"},
		{name: "secondary limit waits for retry-after", rateLimit: 30 * time.Second,
			resp: "HTTP/2.0 429 Too Many Requests\nRetry-After: 30\n\n{\"message\":\"secondary rate limit\"}"},
		{name: "limit with no hint waits a minute", rateLimit: time.Minute,
			resp: "HTTP/2.0 403 Forbidden\n\n{\"message\":\"You have exceeded a secondary rate limit\"}"},
		{name: "plain forbidden is not a limit",
			resp: "HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 4000\n\n{\"message\":\"Resource not accessible\"}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClientAt(t, now)
			if tt.resp != "" {
				put(t, dir, "api-GET-x.http", tt.resp)
			}
			var v any
			_, err := c.getJSON(context.Background(), "x", &v)
			checkGetError(t, err, tt.notFound, tt.rateLimit)
		})
	}
}

// checkGetError wants err to be a miss, a rate limit with that wait (when
// rateLimit is not zero), or neither.
func checkGetError(t *testing.T, err error, notFound bool, rateLimit time.Duration) {
	t.Helper()
	if err == nil {
		t.Fatal("get succeeded, want an error")
	}
	if got := errors.Is(err, ErrNotFound); got != notFound {
		t.Errorf("errors.Is(ErrNotFound) = %v, want %v (err %v)", got, notFound, err)
	}
	var rl *RateLimitError
	limited := errors.As(err, &rl)
	if limited != (rateLimit > 0) || errors.Is(err, ErrRateLimited) != limited {
		t.Fatalf("rate limited = %v, want %v (err %v)", limited, rateLimit > 0, err)
	}
	if limited && rl.RetryAfter != rateLimit {
		t.Errorf("RetryAfter = %v, want %v", rl.RetryAfter, rateLimit)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestParseResponseWithoutAStatusLine(t *testing.T) {
	t.Parallel()
	if _, err := parseResponse("not http"); err == nil {
		t.Error("parseResponse accepted output with no status line")
	}
	r, err := parseResponse("HTTP/2.0 200 OK\r\nEtag: \"x\"\r\n\r\n{}")
	if err != nil || r.status != 200 || r.header("etag") != `"x"` || r.body != "{}" {
		t.Errorf("parseResponse with CRLF = %+v, %v", r, err)
	}
}
