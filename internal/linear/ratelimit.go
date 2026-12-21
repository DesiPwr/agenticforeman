package linear

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// defaultLimitWait is how long a rate limit that names no reset, or one
// already past, is waited out before the retry.
const defaultLimitWait = time.Minute

// rateLimitedCode is the extensions code Linear gives a rate-limited
// GraphQL answer, whatever its HTTP status.
const rateLimitedCode = "RATELIMITED"

// roomCheckEvery is how often a limited wait asks Linear whether it has
// room again. A reset from an earlier limit can be far off while Linear
// already has room: one resume waited 40 minutes with 2,064 of 2,500
// requests left.
const roomCheckEvery = time.Minute

// Limiter holds Linear's rate limit for every client of one API key, so a
// limit one call meets stops the others too. While it is limited, callers
// wait for the reset, and one of them asks Linear whether it has room at
// most once every checkEvery; at the reset, or once Linear reports room,
// one call goes as the retry and the rest wait for its answer, so a limited
// Linear gets no call but the room checks and the retry. The zero value is
// not usable; NewLimiter makes one.
type Limiter struct {
	mu         sync.Mutex
	until      time.Time     // the reset, zero when not limited
	probing    bool          // the retry is in flight
	checking   bool          // a room check is in flight
	nextCheck  time.Time     // the earliest the next room check may go
	checkEvery time.Duration // the least time between room checks
	changed    chan struct{} // closed, and replaced, when until or probing change
}

// NewLimiter returns a limiter that is not limited.
func NewLimiter() *Limiter {
	return &Limiter{changed: make(chan struct{}), checkEvery: roomCheckEvery}
}

// roomCheck asks the tracker, in one cheap call, whether it has room for
// calls again.
type roomCheck func(ctx context.Context) bool

// Until is when Linear's rate limit resets, zero when afm is not limited.
// Once the reset passes it stays set until the retry is answered.
func (l *Limiter) Until() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.until
}

// Limit records a rate limit that resets at at, keeping a later one, as a
// limited answer does.
func (l *Limiter) Limit(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if at.After(l.until) {
		l.limit(at)
		l.signal()
	}
}

// Room records that Linear reported room at at: a limit that would reset
// later ends then, so the retry goes and Home shows the earlier end.
func (l *Limiter) Room(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.until.After(at) {
		l.until = at
		l.signal()
	}
}

// limit sets the reset to at. Linear has just answered with a limit, so the
// first room check waits a full interval. l.mu is held.
func (l *Limiter) limit(at time.Time) {
	l.until = at
	l.nextCheck = time.Now().Add(l.checkEvery)
}

// signal wakes every waiter. l.mu is held.
func (l *Limiter) signal() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// acquire waits until a call may go, asking check whether Linear has room
// while it waits; a nil check waits for the reset. probe is true when the
// call is the retry after a limit, which release must be told the answer of.
func (l *Limiter) acquire(ctx context.Context, check roomCheck) (probe bool, err error) {
	for {
		l.mu.Lock()
		if l.until.IsZero() {
			l.mu.Unlock()
			return false, nil
		}
		now := time.Now()
		wait := l.until.Sub(now)
		if !l.probing && wait <= 0 {
			l.probing = true
			l.mu.Unlock()
			return true, nil
		}
		changed := l.changed
		if l.probing {
			// The retry is in flight: wait for its answer.
			l.mu.Unlock()
			if err := waitFor(ctx, changed, -1); err != nil {
				return false, err
			}
			continue
		}
		mine, wait := l.checkTurn(now, wait, check != nil)
		l.mu.Unlock()
		if mine {
			l.check(ctx, check)
			continue
		}
		// Waiting for the reset or the next room check; a change to the
		// limit wakes it too.
		if err := waitFor(ctx, changed, wait); err != nil {
			return false, err
		}
	}
}

// checkTurn says whether this waiter makes the room check now and, when
// not, how long it waits: until the reset or the next check, whichever is
// first. checks is false for a waiter with no room check. l.mu is held.
func (l *Limiter) checkTurn(now time.Time, wait time.Duration, checks bool) (bool, time.Duration) {
	if !checks {
		return false, wait
	}
	if !l.checking && !now.Before(l.nextCheck) {
		l.checking = true
		l.nextCheck = now.Add(l.checkEvery)
		return true, 0
	}
	return false, min(wait, max(l.nextCheck.Sub(now), 0))
}

// check asks check whether Linear has room and, when it has, ends the
// limit now.
func (l *Limiter) check(ctx context.Context, check roomCheck) {
	room := check(ctx)
	l.mu.Lock()
	l.checking = false
	l.mu.Unlock()
	if room {
		l.Room(time.Now())
	}
}

// waitFor waits until d passes or changed closes, whichever is first; a
// negative d waits for changed alone.
func waitFor(ctx context.Context, changed <-chan struct{}, d time.Duration) error {
	var timeout <-chan time.Time
	if d >= 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timeout = t.C
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for Linear's rate limit to reset: %w", ctx.Err())
	case <-changed:
	case <-timeout:
	}
	return nil
}

// release records a call's answer: limitedTill is its reset when Linear
// rate-limited it, zero when it did not. A retry answered without a limit
// ends the limit.
func (l *Limiter) release(probe bool, limitedTill time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case !limitedTill.IsZero():
		if probe || limitedTill.After(l.until) {
			l.limit(limitedTill)
		}
	case probe:
		l.until = time.Time{}
	}
	if probe {
		l.probing = false
	}
	l.signal()
}

// roomQuery is the room check's call: the smallest query Linear answers.
var roomQuery = []byte(`{"query":"query RoomCheck { viewer { id } }"}`)

// hasRoom asks Linear whether it has room for calls again: its answer to
// the cheapest query is not a limit, and it has requests remaining when it
// says how many. Any failure is no room, so the wait goes on.
func (c *Client) hasRoom(ctx context.Context) bool {
	status, answer, header, err := c.send(ctx, roomQuery)
	if err != nil || status != http.StatusOK || rateLimited(status, answer) {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(header.Get("X-RateLimit-Requests-Remaining")))
	return err != nil || n > 0
}

// rateLimited reports whether Linear's answer is a rate limit: HTTP 429,
// or a GraphQL error coded RATELIMITED, which Linear may send with another
// status.
func rateLimited(status int, body []byte) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if !strings.Contains(string(body), rateLimitedCode) {
		return false
	}
	var envelope struct {
		Errors []struct {
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return false
	}
	for _, e := range envelope.Errors {
		if e.Extensions.Code == rateLimitedCode {
			return true
		}
	}
	return false
}

// retryAt is when a rate-limited call may be retried: the later of Linear's
// requests reset (or, without one, its complexity reset), in epoch
// milliseconds, and Retry-After, in seconds or as a date; or
// defaultLimitWait from now when none is still to come.
func retryAt(h http.Header, now time.Time) time.Time {
	var at time.Time
	for _, name := range []string{"X-RateLimit-Requests-Reset", "X-RateLimit-Complexity-Reset"} {
		if ms, err := strconv.ParseInt(strings.TrimSpace(h.Get(name)), 10, 64); err == nil {
			at = time.UnixMilli(ms)
			break
		}
	}
	ra := strings.TrimSpace(h.Get("Retry-After"))
	if s, err := strconv.Atoi(ra); err == nil {
		at = later(at, now.Add(time.Duration(s)*time.Second))
	} else if d, err := http.ParseTime(ra); err == nil {
		at = later(at, d)
	}
	if !at.After(now) {
		return now.Add(defaultLimitWait)
	}
	return at
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
