package linear

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// limitedServer answers its first request with a rate limit, setting the
// headers limit gives it, and every later one as ok does, recording when
// each request arrived and when the first retry was answered.
type limitedServer struct {
	limit  func(h http.Header) (int, string)
	answer string

	mu        sync.Mutex
	at        []time.Time
	retryDone time.Time
}

func (s *limitedServer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.at = append(s.at, time.Now())
	n := len(s.at)
	s.mu.Unlock()
	if n == 1 {
		code, body := s.limit(w.Header())
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
		return
	}
	// Long enough that a caller let through with the retry would arrive
	// while it is in flight.
	time.Sleep(50 * time.Millisecond)
	if n == 2 {
		s.mu.Lock()
		s.retryDone = time.Now()
		s.mu.Unlock()
	}
	_, _ = w.Write([]byte(s.answer))
}

func (s *limitedServer) arrivals() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.at...)
}

func resetIn(d time.Duration) string {
	return strconv.FormatInt(time.Now().Add(d).UnixMilli(), 10)
}

// A rate limit with a reset or retry time is waited out and the call
// retried, so the caller sees only the answer, never the limit.
func TestARateLimitIsAWaitAndARetry(t *testing.T) {
	tests := []struct {
		name  string
		limit func(h http.Header) (int, string)
		wait  time.Duration
	}{
		{"429 with Linear's reset header", func(h http.Header) (int, string) {
			h.Set("X-RateLimit-Requests-Reset", resetIn(300*time.Millisecond))
			return http.StatusTooManyRequests, `{"errors":[{"message":"Rate limit exceeded. Only 2500 requests are allowed per 1 hour"}]}`
		}, 250 * time.Millisecond},
		{"429 with Retry-After", func(h http.Header) (int, string) {
			h.Set("Retry-After", "1")
			return http.StatusTooManyRequests, `Too Many Requests`
		}, 900 * time.Millisecond},
		{"RATELIMITED GraphQL error", func(h http.Header) (int, string) {
			h.Set("X-RateLimit-Requests-Reset", resetIn(300*time.Millisecond))
			return http.StatusBadRequest, `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`
		}, 250 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { waitsOutTheLimit(t, tt.limit, tt.wait) })
	}
}

// waitsOutTheLimit checks a Get across one limited answer from limit
// succeeds, its retry waiting wait or more.
func waitsOutTheLimit(t *testing.T, limit func(h http.Header) (int, string), wait time.Duration) {
	t.Helper()
	s := &limitedServer{limit: limit, answer: getBody}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := New(srv.URL, testKey, srv.Client())

	got, err := c.Get(context.Background(), "DEV-23")
	if err != nil {
		t.Fatalf("Get across a rate limit: %v, want it waited out", err)
	}
	if got.Key != "DEV-23" {
		t.Errorf("Get = %+v, want DEV-23", got)
	}
	at := s.arrivals()
	if len(at) != 2 {
		t.Fatalf("requests = %d, want the limited one and one retry", len(at))
	}
	if waited := at[1].Sub(at[0]); waited < wait {
		t.Errorf("retried after %s, want it to wait for the reset (%s or more)", waited, wait)
	}
	if until := c.Limiter().Until(); !until.IsZero() {
		t.Errorf("Until() = %s after the retry answered, want zero", until)
	}
}

// While Linear is rate-limited the only call made is the retry: callers
// that come along wait, and go once it answers.
func TestARateLimitedTrackerGetsOnlyTheRetry(t *testing.T) {
	s := &limitedServer{answer: getBody, limit: func(h http.Header) (int, string) {
		h.Set("X-RateLimit-Requests-Reset", resetIn(300*time.Millisecond))
		return http.StatusTooManyRequests, `{}`
	}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := New(srv.URL, testKey, srv.Client())

	limited := make(chan struct{})
	go func() {
		for c.Limiter().Until().IsZero() {
			time.Sleep(time.Millisecond)
		}
		close(limited)
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	call := func() {
		defer wg.Done()
		_, err := c.Get(context.Background(), "DEV-23")
		errs <- err
	}
	wg.Add(1)
	go call()
	<-limited
	reset := c.Limiter().Until()
	for range 3 {
		wg.Add(1)
		go call()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("Get: %v, want every call answered after the reset", err)
		}
	}
	at := s.arrivals()
	if len(at) != 5 {
		t.Fatalf("requests = %d, want 5: the limited one, then one each", len(at))
	}
	for _, a := range at[1:] {
		if a.Before(reset.Add(-5 * time.Millisecond)) {
			t.Errorf("a request arrived at %s, before the reset at %s", a, reset)
		}
	}
	s.mu.Lock()
	retried := s.retryDone
	s.mu.Unlock()
	for _, a := range at[2:] {
		if a.Before(retried) {
			t.Errorf("a request arrived at %s, while the retry was in flight until %s", a, retried)
		}
	}
}

// Calls made after the retry answers are not held: the limit is over.
func TestALimitEndsWhenTheRetryAnswers(t *testing.T) {
	l := NewLimiter()
	l.Limit(time.Now().Add(20 * time.Millisecond))
	probe, err := l.acquire(context.Background(), nil)
	if err != nil || !probe {
		t.Fatalf("acquire after the reset = %v, %v, want the retry", probe, err)
	}
	l.release(probe, time.Time{})
	probe, err = l.acquire(context.Background(), nil)
	if err != nil || probe {
		t.Errorf("acquire once the retry answered = %v, %v, want an ordinary call", probe, err)
	}
	l.release(probe, time.Time{})
}

// A caller that gives up while waiting for the reset gets its context's
// error at once, not after the wait.
func TestAWaitForTheResetEndsWithItsContext(t *testing.T) {
	l := NewLimiter()
	l.Limit(time.Now().Add(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := l.acquire(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("acquire = %v, want the context's deadline", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("acquire returned after %s, want it at the deadline", time.Since(start))
	}
}

func TestRetryAt(t *testing.T) {
	now := time.Date(2026, 12, 10, 3, 55, 0, 0, time.UTC)
	tests := []struct {
		name   string
		header map[string]string
		want   time.Time
	}{
		{"Linear's requests reset, in epoch milliseconds",
			map[string]string{"X-RateLimit-Requests-Reset": strconv.FormatInt(now.Add(9*time.Minute).UnixMilli(), 10)},
			now.Add(9 * time.Minute)},
		{"complexity reset when requests says none",
			map[string]string{"X-RateLimit-Complexity-Reset": strconv.FormatInt(now.Add(2*time.Minute).UnixMilli(), 10)},
			now.Add(2 * time.Minute)},
		{"Retry-After in seconds", map[string]string{"Retry-After": "30"}, now.Add(30 * time.Second)},
		{"Retry-After as a date", map[string]string{"Retry-After": now.Add(time.Hour).Format(http.TimeFormat)}, now.Add(time.Hour)},
		{"the later of the two", map[string]string{
			"X-RateLimit-Requests-Reset": strconv.FormatInt(now.Add(time.Minute).UnixMilli(), 10),
			"Retry-After":                "600",
		}, now.Add(10 * time.Minute)},
		{"a reset already past waits the default", map[string]string{
			"X-RateLimit-Requests-Reset": strconv.FormatInt(now.Add(-time.Minute).UnixMilli(), 10),
		}, now.Add(defaultLimitWait)},
		{"no time at all waits the default", nil, now.Add(defaultLimitWait)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tt.header {
				h.Set(k, v)
			}
			if got := retryAt(h, now); !got.Equal(tt.want) {
				t.Errorf("retryAt = %s, want %s", got, tt.want)
			}
		})
	}
}

// Clients made with one limiter share its limit: Linear's allowance is
// the API key's, not one client's.
func TestClientsShareALimiter(t *testing.T) {
	l := NewLimiter()
	a := New("http://a", testKey, nil).WithLimiter(l)
	b := New("http://b", testKey, nil).WithLimiter(l)
	at := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	a.Limiter().Limit(at)
	if got := b.Limiter().Until(); !got.Equal(at) {
		t.Errorf("b's Until() = %s, want a's limit %s", got, at)
	}
	if New("http://c", testKey, nil).Limiter().Until() != (time.Time{}) {
		t.Error("a client made without the shared limiter shares its limit, want its own")
	}
}

// refillServer rate-limits its first call with a reset far off, then
// answers room checks (queries for the viewer) with no requests remaining
// until refill, and with room after; every other call is answered as ok.
type refillServer struct {
	reset  time.Time
	refill time.Time
	answer string

	mu     sync.Mutex
	calls  []time.Time // every call but the room checks
	checks []time.Time
}

func (s *refillServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.Contains(string(body), "viewer") {
		s.checks = append(s.checks, now)
		remaining := "0"
		if !now.Before(s.refill) {
			remaining = "2064"
		}
		w.Header().Set("X-RateLimit-Requests-Remaining", remaining)
		_, _ = w.Write([]byte(`{"data":{"viewer":{"id":"u"}}}`))
		return
	}
	s.calls = append(s.calls, now)
	if len(s.calls) == 1 {
		w.Header().Set("X-RateLimit-Requests-Reset", strconv.FormatInt(s.reset.UnixMilli(), 10))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{}`))
		return
	}
	_, _ = w.Write([]byte(s.answer))
}

// A wait ends when the tracker reports room, not at the stored reset: the
// retry goes at the first check after the allowance refills.
func TestARateLimitWaitEndsWhenTheTrackerHasRoom(t *testing.T) {
	start := time.Now()
	s := &refillServer{reset: start.Add(5 * time.Second), refill: start.Add(300 * time.Millisecond), answer: getBody}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := New(srv.URL, testKey, srv.Client())
	every := 100 * time.Millisecond
	c.Limiter().checkEvery = every

	var wg sync.WaitGroup
	call := func() {
		defer wg.Done()
		if _, err := c.Get(context.Background(), "DEV-23"); err != nil {
			t.Errorf("Get across a rate limit: %v", err)
		}
	}
	wg.Add(1)
	go call()
	for c.Limiter().Until().IsZero() {
		time.Sleep(time.Millisecond)
	}
	// More waiters share the room checks rather than each making its own.
	for range 2 {
		wg.Add(1)
		go call()
	}
	wg.Wait()

	s.mu.Lock()
	calls, checks := s.calls, s.checks
	s.mu.Unlock()
	if len(calls) != 4 {
		t.Fatalf("calls = %d, want the limited one, the retry and one each after", len(calls))
	}
	retry := calls[1]
	if retry.Before(s.refill) {
		t.Errorf("retried %s before the refill, want it after the tracker reports room", s.refill.Sub(retry))
	}
	if !retry.Before(s.reset) {
		t.Errorf("retried at the stored reset (%s after start), want it at the refill", retry.Sub(start))
	}
	if late := retry.Sub(s.refill); late > every+200*time.Millisecond {
		t.Errorf("retried %s after the refill, want it within one check interval", late)
	}
	for i := 1; i < len(checks); i++ {
		if gap := checks[i].Sub(checks[i-1]); gap < every-10*time.Millisecond {
			t.Errorf("room checks %d and %d came %s apart, want at most one every %s", i-1, i, gap, every)
		}
	}
	if until := c.Limiter().Until(); !until.IsZero() {
		t.Errorf("Until() = %s after the retry answered, want zero", until)
	}
}

// The room check reports room only for an ok answer with requests left,
// or one that does not say how many.
func TestHasRoom(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		remaining string
		body      string
		want      bool
	}{
		{"requests remaining", http.StatusOK, "2064", `{"data":{"viewer":{"id":"u"}}}`, true},
		{"no count given", http.StatusOK, "", `{"data":{"viewer":{"id":"u"}}}`, true},
		{"none remaining", http.StatusOK, "0", `{"data":{"viewer":{"id":"u"}}}`, false},
		{"still limited", http.StatusTooManyRequests, "", `{}`, false},
		{"limited GraphQL error", http.StatusOK, "", `{"errors":[{"message":"x","extensions":{"code":"RATELIMITED"}}]}`, false},
		{"server error", http.StatusInternalServerError, "", `oops`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.remaining != "" {
					w.Header().Set("X-RateLimit-Requests-Remaining", tt.remaining)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)
			if got := New(srv.URL, testKey, srv.Client()).hasRoom(context.Background()); got != tt.want {
				t.Errorf("hasRoom = %t, want %t", got, tt.want)
			}
		})
	}
	if New("http://127.0.0.1:1", testKey, nil).hasRoom(context.Background()) {
		t.Error("hasRoom = true when Linear cannot be reached, want false")
	}
}

// Room reported before the stored reset moves the limit's end earlier, so
// Home shows the new end; room reported later changes nothing.
func TestRoomMovesTheEndEarlier(t *testing.T) {
	l := NewLimiter()
	reset := time.Now().Add(time.Hour)
	l.Limit(reset)
	l.Room(reset.Add(time.Minute))
	if got := l.Until(); !got.Equal(reset) {
		t.Errorf("Until() after room past the reset = %s, want the reset %s", got, reset)
	}
	now := time.Now()
	l.Room(now)
	if got := l.Until(); !got.Equal(now) {
		t.Errorf("Until() after room now = %s, want %s", got, now)
	}
	free := NewLimiter()
	free.Room(now)
	if got := free.Until(); !got.IsZero() {
		t.Errorf("Room on an unlimited limiter set Until() = %s, want zero", got)
	}
}
