package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrRateLimited is wrapped by every *RateLimitError, so callers can test
// for it with errors.Is.
var ErrRateLimited = errors.New("GitHub rate limit reached")

// ErrForbidden is wrapped by a 403 that is not a rate limit: GitHub will not
// show the resource to afm, so asking again will not help.
var ErrForbidden = errors.New("HTTP 403")

// RateLimitError says GitHub refused a request for its rate limit, and how
// long to wait before asking again. A caller must not retry sooner.
type RateLimitError struct {
	RetryAfter time.Duration
	Message    string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s (retry after %s): %s", ErrRateLimited, e.RetryAfter, e.Message)
}

// Unwrap lets errors.Is find ErrRateLimited.
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

// defaultRetry is the wait when GitHub limits a request without saying how
// long for, as its documentation advises for secondary limits.
const defaultRetry = time.Minute

type cached struct {
	etag string
	body string
	used uint64 // the Client's uses when last read or written
	// at is when GitHub last confirmed the answer, zero once a write may
	// have changed it; st is the pull request's stamp then.
	at time.Time
	st stamp
}

// stamp is a pull request's head commit and updated time as GitHub last
// reported them. Its reviews, checks and files only change when one of them
// moves, a check's result aside, which the slow refresh catches.
type stamp struct {
	head    string
	updated string
}

// rulesStamp stamps branch rules, which change too rarely to read every
// poll: they are read again at the slow refresh.
var rulesStamp = stamp{head: "branch rules", updated: "branch rules"}

// sameRead is how long a shared client uses an answer again without asking:
// under the 30-second poll, so the scheduler and the pull request watcher
// polling together read each resource once.
const sameRead = 20 * time.Second

// slowRefresh is how often a read that only matters when its pull request
// changed is asked again while it does not.
const slowRefresh = 5 * time.Minute

type response struct {
	status  int
	headers map[string]string // lower-case names
	body    string
}

func (r response) header(name string) string { return r.headers[strings.ToLower(name)] }

// getJSON reads a REST path into v. It sends the ETag of the last answer for
// the path in If-None-Match, so an unchanged resource comes back 304, which
// GitHub does not count against the rate limit (measured in DEV-8); the
// remembered body is decoded instead. changed is false for a 304.
func (c *Client) getJSON(ctx context.Context, path string, v any) (changed bool, err error) {
	return c.read(ctx, path, stamp{}, v)
}

// getSettled is getJSON for a read that only matters when its pull request
// changed: a reusing client answers it from the cache while st, the pull
// request's stamp, is what it was at the last read, until slowRefresh.
func (c *Client) getSettled(ctx context.Context, path string, st stamp, v any) (changed bool, err error) {
	return c.read(ctx, path, st, v)
}

func (c *Client) read(ctx context.Context, path string, st stamp, v any) (changed bool, err error) {
	prev, had := c.lookup(path)
	if had && c.reusable(prev, st) {
		c.meter.record(APIREST, restKind("GET", path), hitCached)
		if err := json.Unmarshal([]byte(prev.body), v); err != nil {
			return false, fmt.Errorf("GET %s: decode: %w", path, err)
		}
		return false, nil
	}
	args := []string{"api", "-i", "-X", "GET"}
	if had && prev.etag != "" {
		args = append(args, "-H", "If-None-Match: "+prev.etag)
	}
	mark, idle := c.writeMark()
	r, err := c.api(ctx, append(args, path)...)
	if err != nil {
		return false, err
	}
	// A write this read overlapped may have changed the answer after GitHub
	// gave it, so it is kept unconfirmed: asked for again, conditionally.
	at := c.now()
	if !c.untouched(mark, idle) {
		at = time.Time{}
	}
	body := r.body
	switch {
	case r.status == 304 && !had:
		return false, fmt.Errorf("GET %s: GitHub answered 304 Not Modified, but afm has no earlier answer cached", path)
	case r.status == 304:
		body = prev.body
		prev.at, prev.st = at, st
		c.remember(path, prev)
	default:
		c.remember(path, cached{etag: r.header("etag"), body: body, at: at, st: st})
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		return false, fmt.Errorf("GET %s: decode: %w", path, err)
	}
	return r.status != 304, nil
}

// reusable says a reusing client may answer from e without asking: it was
// read moments ago, or it is stamped st and the slow refresh is not due.
func (c *Client) reusable(e cached, st stamp) bool {
	if !c.reuse || e.at.IsZero() {
		return false
	}
	age := c.now().Sub(e.at)
	if age < sameRead {
		return true
	}
	return st != (stamp{}) && st == e.st && age < slowRefresh
}

// startWrite makes every cached answer be asked for again, conditionally,
// as a write that may change it starts, and counts the write as under way
// until the returned func ends it.
func (c *Client) startWrite() (end func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writing++
	c.writes++
	for p, e := range c.cache {
		e.at = time.Time{}
		c.cache[p] = e
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.writing--
		c.writes++
	}
}

// writeMark is the writes so far, and whether none is under way.
func (c *Client) writeMark() (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes, c.writing == 0
}

// untouched reports whether no write started or ended since mark, taken
// with none under way: a read made in between answers from after every
// write, so it may be used again unasked.
func (c *Client) untouched(mark uint64, idle bool) bool {
	now, _ := c.writeMark()
	return idle && now == mark
}

// setStamp keeps a pull request's stamp as just read.
func (c *Client) setStamp(number int, st stamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The old head is forgotten, so heads holds only heads still open.
	if old, ok := c.stamps[number]; ok && old.head != st.head {
		delete(c.heads, old.head)
	}
	c.stamps[number] = st
	c.heads[st.head] = st
}

// stampOf is pull request number's stamp as last read; zero before any
// read, which no cached answer matches.
func (c *Client) stampOf(number int) stamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stamps[number]
}

// headStamp is the stamp of the pull request last read with head sha.
func (c *Client) headStamp(sha string) stamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.heads[sha]
}

// lookup returns path's cached answer, marking it used.
func (c *Client) lookup(path string) (cached, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[path]
	if ok {
		c.uses++
		e.used = c.uses
		c.cache[path] = e
	}
	return e, ok
}

// remember caches path's answer. A full cache first drops the entry least
// recently used; the scan is short next to the gh call before it.
func (c *Client) remember(path string, e cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.cache[path]; !ok && len(c.cache) >= c.cacheMax {
		oldest, first := "", true
		for p, x := range c.cache {
			if first || x.used < c.cache[oldest].used {
				oldest, first = p, false
			}
		}
		delete(c.cache, oldest)
	}
	c.uses++
	e.used = c.uses
	c.cache[path] = e
}

// api runs `gh api -i` and returns the response. gh exits non-zero for any
// status over 299, 304 included, so the printed status line decides, not the
// exit code. Statuses other than 2xx and 304 become errors: a rate limit as
// *RateLimitError, a 404 wrapping ErrNotFound, any other 403 wrapping
// ErrForbidden.
func (c *Client) api(ctx context.Context, args ...string) (response, error) {
	return c.apiIn(ctx, "", args...)
}

// apiIn is api with stdin, such as a JSON body gh reads with --input -.
func (c *Client) apiIn(ctx context.Context, stdin string, args ...string) (response, error) {
	path := args[len(args)-1]
	method := methodOf(args)
	if path != "graphql" && method != "GET" {
		defer c.startWrite()()
	}
	stdout, stderr, runErr := c.run(ctx, stdin, args...)
	r, err := parseResponse(stdout)
	c.count(path, method, r)
	if err != nil {
		if runErr != nil {
			return response{}, fmt.Errorf("gh api %s: %w: %s", path, runErr, stderr)
		}
		return response{}, fmt.Errorf("gh api %s: %w", path, err)
	}
	switch {
	case r.status < 300 || r.status == 304:
		return r, nil
	case r.status == 404:
		return r, fmt.Errorf("gh api %s: %w", path, ErrNotFound)
	}
	if rl := c.rateLimit(r); rl != nil {
		return r, fmt.Errorf("gh api %s: %w", path, rl)
	}
	if r.status == 403 {
		return r, fmt.Errorf("gh api %s: %w: %s", path, ErrForbidden, message(r.body))
	}
	return r, fmt.Errorf("gh api %s: HTTP %d: %s", path, r.status, message(r.body))
}

// count counts one `gh api` call and keeps the allowance its answer
// reports. An answer gh could not print is counted as a full call.
func (c *Client) count(path, method string, r response) {
	if path == "graphql" {
		c.meter.record(APIGraphQL, "graphql", hitNone)
		return
	}
	h := hitNone
	if r.status == 304 {
		h = hitNotModified
	}
	c.meter.record(APIREST, restKind(method, path), h)
	c.meter.observe(r)
}

// methodOf is the method `gh api` args name with -X; GET when none.
func methodOf(args []string) string {
	for i, a := range args[:len(args)-1] {
		if a == "-X" {
			return args[i+1]
		}
	}
	return "GET"
}

// rateLimit reads GitHub's documented signs of a limit: 429, or 403 with no
// requests remaining, a Retry-After, or a message naming the rate limit.
func (c *Client) rateLimit(r response) *RateLimitError {
	if r.status != 403 && r.status != 429 {
		return nil
	}
	msg := message(r.body)
	limited := r.status == 429 || r.header("x-ratelimit-remaining") == "0" || r.header("retry-after") != "" ||
		strings.Contains(strings.ToLower(msg), "rate limit")
	if !limited {
		return nil
	}
	wait := defaultRetry
	if s, err := strconv.Atoi(r.header("retry-after")); err == nil && s > 0 {
		wait = time.Duration(s) * time.Second
	} else if reset, err := strconv.ParseInt(r.header("x-ratelimit-reset"), 10, 64); err == nil {
		if d := time.Unix(reset, 0).Sub(c.now()); d > 0 {
			wait = d
		}
	}
	return &RateLimitError{RetryAfter: wait, Message: msg}
}

func message(body string) string {
	var v struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &v) == nil && v.Message != "" {
		return v.Message
	}
	return strings.TrimSpace(body)
}

// parseResponse reads what `gh api -i` prints: a status line such as
// "HTTP/2.0 200 OK", headers, a blank line, then the body.
func parseResponse(out string) (response, error) {
	out = strings.ReplaceAll(out, "\r\n", "\n")
	head, body, _ := strings.Cut(out, "\n\n")
	lines := strings.Split(head, "\n")
	fields := strings.Fields(lines[0])
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return response{}, fmt.Errorf("no HTTP status line in gh's output %q", firstLine(out))
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return response{}, fmt.Errorf("status in %q: %w", lines[0], err)
	}
	r := response{status: status, headers: map[string]string{}, body: body}
	for _, l := range lines[1:] {
		if k, v, ok := strings.Cut(l, ":"); ok {
			r.headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return r, nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}
