package github

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// countingGitHub is a fake GitHub that runs in the test, counting every
// call. It answers `gh api` GETs from bodies by path, each with an ETag, so
// an unchanged body comes back 304, and reports the REST allowance left.
type countingGitHub struct {
	mu        sync.Mutex
	bodies    map[string]string // by REST path
	calls     map[string]int    // REST calls by path, 304s included
	rest      int
	graphql   int
	limit     int
	remaining int
	reset     time.Time
}

func newCountingGitHub() *countingGitHub {
	return &countingGitHub{bodies: map[string]string{}, calls: map[string]int{}, limit: 5000, remaining: 5000,
		reset: time.Unix(1_800_000_000, 0)}
}

func (g *countingGitHub) set(path, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bodies[path] = body
}

func (g *countingGitHub) restCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rest
}

func (g *countingGitHub) exec(_ context.Context, _ string, args []string) (string, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if args[0] != "api" {
		g.graphql++
		return "[]", "", nil
	}
	path, inm := args[len(args)-1], ""
	for i, a := range args {
		if a == "-H" {
			inm, _ = strings.CutPrefix(args[i+1], "If-None-Match: ")
		}
	}
	if path == "graphql" {
		g.graphql++
		return "HTTP/2.0 200 OK\n\n{}", "", nil
	}
	g.rest++
	g.calls[path]++
	body, ok := g.bodies[path]
	if !ok {
		return "HTTP/2.0 404 Not Found\n\n{\"message\":\"Not Found\"}", "", fmt.Errorf("exit status 1")
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(body))
	etag := fmt.Sprintf("%q", strconv.FormatUint(h.Sum64(), 16))
	rate := fmt.Sprintf("X-Ratelimit-Limit: %d\nX-Ratelimit-Remaining: %d\nX-Ratelimit-Reset: %d\nX-Ratelimit-Resource: core\n",
		g.limit, g.remaining, g.reset.Unix())
	if inm == etag {
		return "HTTP/2.0 304 Not Modified\nEtag: " + etag + "\n" + rate + "\n", "", fmt.Errorf("exit status 1")
	}
	return "HTTP/2.0 200 OK\nEtag: " + etag + "\n" + rate + "\n" + body, "", nil
}

// clock is a test's time, moved by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// openPR gives the fake an open pull request n on its own head commit, with
// a review, green checks and no statuses, on main whose rules require none.
func openPR(g *countingGitHub, n int, updated string) {
	head := fmt.Sprintf("h%d", n)
	g.set(fmt.Sprintf("repos/o/r/pulls/%d", n), fmt.Sprintf(
		`{"number":%d,"state":"open","merged":false,"html_url":"u%d","head":{"sha":%q},"base":{"ref":"main"},"updated_at":%q}`,
		n, n, head, updated))
	g.set(fmt.Sprintf("repos/o/r/pulls/%d/reviews?per_page=100", n), approved)
	g.set(fmt.Sprintf("repos/o/r/commits/%s/check-runs?per_page=100", head), green)
	g.set(fmt.Sprintf("repos/o/r/commits/%s/status?per_page=100", head), noStatuses)
	g.set("repos/o/r/rules/branches/main", `[]`)
}

func sharedClient(t *testing.T, g *countingGitHub, clk *clock, log *slog.Logger) *Client {
	t.Helper()
	pool := NewPool(Config{Exec: g.exec, Now: clk.now, Reuse: true, Meter: NewMeter(clk.now, log)})
	c, err := pool.Client("o/r")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pollAll is one 30-second poll as a server makes it: the pull request
// watcher reads each pull request, then the scheduler reads its CI.
func pollAll(t *testing.T, src *Source, c *Client, watches []Watch) {
	t.Helper()
	ctx := context.Background()
	if _, err := src.Poll(ctx, watches); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	for _, w := range watches {
		if _, err := c.CIStatus(ctx, w.PR, nil); err != nil {
			t.Fatalf("CIStatus %d: %v", w.PR, err)
		}
	}
}

func fivePRs(g *countingGitHub) []Watch {
	var watches []Watch
	for n := 1; n <= 5; n++ {
		openPR(g, n, "2026-12-05T10:00:00Z")
		watches = append(watches, Watch{Key: fmt.Sprintf("DEV-%d", n), PR: n})
	}
	return watches
}

// Five open pull requests polled every 30 seconds for an hour cost under
// 1000 REST calls, 304s included.
func TestFivePullRequestsAnHourStayUnderBudget(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	c := sharedClient(t, g, clk, nil)
	watches := fivePRs(g)
	src := NewSource(c)
	// 120 polls, the last 59 minutes 30 seconds after the first, so the
	// meter's last hour holds them all.
	for i := range 120 {
		if i > 0 {
			clk.add(30 * time.Second)
		}
		pollAll(t, src, c, watches)
	}
	if n := g.restCalls(); n >= 1000 {
		t.Fatalf("an hour of polls made %d REST calls, want under 1000: %v", n, g.calls)
	}
	u := c.Meter().Usage()
	if u.REST+u.NotModified != g.restCalls() {
		t.Errorf("meter counted %d full and %d 304 calls, the fake answered %d", u.REST, u.NotModified, g.restCalls())
	}
	if u.Cached == 0 || u.Remaining != 5000 || u.Limit != 5000 {
		t.Errorf("usage = %+v, want cache hits and the allowance read", u)
	}
}

// Once read, an unchanged pull request costs one conditional read of the
// pull request in a poll, answered 304 and not charged, and nothing else.
func TestUnchangedPullRequestCostsNoNewCalls(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	c := sharedClient(t, g, clk, nil)
	watches := fivePRs(g)
	src := NewSource(c)
	pollAll(t, src, c, watches)
	before, used := g.restCalls(), c.Meter().Usage()
	clk.add(30 * time.Second)
	pollAll(t, src, c, watches)
	after := c.Meter().Usage()
	if got := g.restCalls() - before; got != len(watches) {
		t.Errorf("second poll made %d REST calls, want %d (one per pull request): %v", got, len(watches), g.calls)
	}
	if after.REST != used.REST || after.NotModified-used.NotModified != len(watches) {
		t.Errorf("second poll: %d charged calls and %d 304s, want none and %d", after.REST-used.REST,
			after.NotModified-used.NotModified, len(watches))
	}
}

// A pull request whose updated time moves has its reviews read again at
// once; one that does not, only at the slow refresh.
func TestSettledReadsWaitForAChangeOrTheSlowRefresh(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	c := sharedClient(t, g, clk, nil)
	watches := fivePRs(g)[:1]
	src := NewSource(c)
	reviews := "repos/o/r/pulls/1/reviews?per_page=100"
	steps := []struct {
		name    string
		wait    time.Duration
		updated string
		want    int // reviews reads so far
	}{
		{name: "first poll", want: 1},
		{name: "unchanged", wait: 30 * time.Second, want: 1},
		{name: "updated", wait: 30 * time.Second, updated: "2026-12-05T10:01:00Z", want: 2},
		{name: "unchanged again", wait: 4 * time.Minute, want: 2},
		{name: "slow refresh", wait: time.Minute + time.Second, want: 3},
	}
	for _, s := range steps {
		clk.add(s.wait)
		if s.updated != "" {
			openPR(g, 1, s.updated)
		}
		pollAll(t, src, c, watches)
		g.mu.Lock()
		got := g.calls[reviews]
		g.mu.Unlock()
		if got != s.want {
			t.Errorf("%s: reviews read %d times, want %d", s.name, got, s.want)
		}
	}
}

// A write makes the next read ask GitHub again, rather than use an answer
// the write may have changed.
func TestAWriteEndsReuse(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	c := sharedClient(t, g, clk, nil)
	fivePRs(g)
	ctx := context.Background()
	g.set("repos/o/r/pulls/1/merge", `{"sha":"m1","merged":true}`)
	pull := "repos/o/r/pulls/1"
	for _, step := range []func() error{
		func() error { _, err := c.Pull(ctx, 1); return err },
		func() error { _, err := c.Pull(ctx, 1); return err },
		func() error { _, err := c.Merge(ctx, 1, MethodSquash, "h1", ""); return err },
		func() error { _, err := c.Pull(ctx, 1); return err },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if got := g.calls[pull]; got != 2 {
		t.Errorf("pull request read %d times, want 2: once, reused, then again after the merge", got)
	}
}

// A read under way as a write starts may answer from before the write. It
// is kept for a conditional read, but not used again unasked, so a merge's
// read-back sees the merge even while a page's read of the same pull request
// was in flight.
func TestAReadAWriteOverlapsIsNotUsedAgainUnasked(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	fivePRs(g)
	g.set("repos/o/r/pulls/1/merge", `{"sha":"m1","merged":true}`)
	pull := "repos/o/r/pulls/1"
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	// The first read of the pull request has GitHub's answer, then waits
	// until the merge is done before it returns.
	exec := func(ctx context.Context, stdin string, args []string) (string, string, error) {
		out, errOut, err := g.exec(ctx, stdin, args)
		if args[len(args)-1] == pull {
			once.Do(func() {
				close(started)
				<-release
			})
		}
		return out, errOut, err
	}
	c, err := NewPool(Config{Exec: exec, Now: clk.now, Reuse: true}).Client("o/r")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		_, err := c.Pull(ctx, 1)
		done <- err
	}()
	<-started
	if _, err := c.Merge(ctx, 1, MethodSquash, "h1", ""); err != nil {
		t.Fatal(err)
	}
	g.set(pull, `{"number":1,"state":"closed","merged":true,"merge_commit_sha":"m1","html_url":"u1","head":{"sha":"h1"},"base":{"ref":"main"},"updated_at":"2026-12-05T10:05:00Z"}`)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p, err := c.Pull(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != Merged {
		t.Errorf("pull request reads %s after the merge, want %s: the read the merge overlapped was used again", p.State, Merged)
	}
}

// Clients that are not shared keep reading every time, as before.
func TestAClientOfItsOwnDoesNotReuse(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_799_990_000, 0)}
	c, err := New(Config{Repo: "o/r", Exec: g.exec, Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	fivePRs(g)
	for range 2 {
		if _, err := c.Reviews(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := g.calls["repos/o/r/pulls/1/reviews?per_page=100"]; got != 2 {
		t.Errorf("reviews read %d times, want 2", got)
	}
}

func TestPoolSharesOneClientPerRepo(t *testing.T) {
	t.Parallel()
	pool := NewPool(Config{})
	a, err := pool.Client("o/r")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pool.Client("o/r")
	other, _ := pool.Client("o/s")
	if a != b || a == other {
		t.Fatalf("clients: %p %p %p, want the same for o/r and another for o/s", a, b, other)
	}
	if a.Meter() != pool.Meter() || other.Meter() != pool.Meter() {
		t.Error("the pool's clients do not share its meter")
	}
	if _, err := pool.Client("not a repo"); err == nil {
		t.Error("a bad repo name was accepted")
	}
}

// Under a tenth of the allowance left, the meter says so once in the log,
// the notice names the reset, and the watcher waits longer between polls,
// never past the reset.
func TestLowAllowanceSlowsPollingAndShowsTheNotice(t *testing.T) {
	t.Parallel()
	g, clk := newCountingGitHub(), &clock{t: time.Unix(1_800_000_000-1800, 0)}
	g.remaining = 400
	var logged bytes.Buffer
	c := sharedClient(t, g, clk, slog.New(slog.NewTextHandler(&logged, nil)))
	watches := fivePRs(g)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var waits []time.Duration
	cfg := RunConfig{Interval: 30 * time.Second, Sleep: func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		clk.add(d)
		if len(waits) == 3 {
			cancel()
			return ctx.Err()
		}
		return nil
	}}
	_ = NewSource(c).Run(ctx, cfg, func(context.Context) ([]Watch, error) { return watches, nil }, discardSink{})
	if waits[0] != lowPoll {
		t.Errorf("first wait while low = %s, want %s", waits[0], lowPoll)
	}
	low, reset := c.Meter().Low()
	if !low || !reset.Equal(g.reset) {
		t.Errorf("Low = %v, %s; want true, %s", low, reset, g.reset)
	}
	if got, want := c.Meter().LowNotice(time.UTC), "GitHub API limit low, resets at "+g.reset.UTC().Format("15:04"); got != want {
		t.Errorf("notice = %q, want %q", got, want)
	}
	if n := strings.Count(logged.String(), "GitHub API limit low"); n != 1 {
		t.Errorf("the slow-down was logged %d times, want once:\n%s", n, logged.String())
	}
	clk.add(time.Hour)
	if low, _ := c.Meter().Low(); low || c.Meter().LowNotice(time.UTC) != "" {
		t.Error("still low after the reset")
	}
}

func TestSlowWaitStopsAtTheReset(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ wait, untilReset, want time.Duration }{
		{30 * time.Second, time.Hour, lowPoll},
		{30 * time.Second, 2 * time.Minute, 2 * time.Minute},
		{30 * time.Second, time.Second, 30 * time.Second},
		{20 * time.Minute, time.Hour, 20 * time.Minute},
	} {
		if got := slowWait(tt.wait, tt.untilReset); got != tt.want {
			t.Errorf("slowWait(%s, %s) = %s, want %s", tt.wait, tt.untilReset, got, tt.want)
		}
	}
}

type discardSink struct{}

func (discardSink) Emit(context.Context, Event) error { return nil }

// The meter logs each hour's total when the next hour's first call comes.
func TestMeterLogsEachHoursTotal(t *testing.T) {
	t.Parallel()
	clk := &clock{t: time.Unix(1_799_990_000, 0)}
	var logged bytes.Buffer
	m := NewMeter(clk.now, slog.New(slog.NewTextHandler(&logged, nil)))
	m.record(APIREST, "pulls", hitNone)
	m.record(APIREST, "pulls", hitNotModified)
	m.record(APIGraphQL, "pr view", hitNone)
	m.record(APIREST, "pulls/reviews", hitCached)
	if logged.Len() != 0 {
		t.Fatalf("logged before the hour ended: %s", logged.String())
	}
	clk.add(time.Hour)
	m.record(APIREST, "pulls", hitNone)
	want := `msg="GitHub calls in the last hour" rest=1 graphql=1 not_modified=1 cached=1 by_kind="graphql pr view=1 rest pulls=2"`
	if !strings.Contains(logged.String(), want) {
		t.Errorf("log = %s\nwant it to hold %s", logged.String(), want)
	}
	if u := m.Usage(); u.REST != 1 || u.GraphQL != 0 || u.Cached != 0 {
		t.Errorf("last hour's usage = %+v, want only the newest call", u)
	}
}

func TestRestKind(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ method, path, want string }{
		{"GET", "repos/o/r", "repo"},
		{"GET", "repos/o/r/pulls/5", "pulls"},
		{"GET", "repos/o/r/pulls/5/reviews?per_page=100", "pulls/reviews"},
		{"GET", "repos/o/r/commits/abc/check-runs?per_page=100", "commits/check-runs"},
		{"GET", "repos/o/r/rules/branches/main", "rules"},
		{"GET", "repos/o/r/contents/.github/CODEOWNERS?ref=main", "contents"},
		{"PUT", "repos/o/r/pulls/5/merge", "PUT pulls/merge"},
		{"GET", "user", "user"},
	} {
		if got := restKind(tt.method, tt.path); got != tt.want {
			t.Errorf("restKind(%s, %s) = %q, want %q", tt.method, tt.path, got, tt.want)
		}
	}
}
