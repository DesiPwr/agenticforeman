package github

import (
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The APIs a call is counted under. gh's pr commands read through GraphQL.
const (
	APIREST    = "rest"
	APIGraphQL = "graphql"
)

// lowShare is the share of the REST limit under which afm slows down: with
// a tenth left it still has room for the merges a person confirms.
const lowShare = 10

// Meter counts afm's GitHub calls across every client that shares it, and
// keeps the REST allowance GitHub last reported. A 304 is counted apart
// from a full answer, as GitHub does not charge it, and a read afm answered
// from its own memory without asking is counted apart again.
type Meter struct {
	now func() time.Time
	log *slog.Logger

	mu    sync.Mutex
	calls []call // the last hour's, oldest first
	// hourStart and hour total the calls since the hour began, logged when
	// it ends.
	hourStart time.Time
	hour      Usage
	limit     int
	remaining int
	reset     time.Time
	lowSaid   bool // the slow-down was logged for this reset
}

type call struct {
	at   time.Time
	api  string
	kind string
	hit  hit
}

type hit int

const (
	hitNone        hit = iota // a full answer GitHub charges
	hitNotModified            // a 304, which GitHub does not charge
	hitCached                 // answered from afm's memory; no call made
)

// Usage is what a Meter counted in the last hour, and the REST allowance
// GitHub last reported. REST and GraphQL count calls GitHub answered in
// full; NotModified the REST 304s, and Cached the reads afm answered itself.
// ByKind counts both kinds of call by endpoint, such as "rest pulls/reviews".
// Limit is zero until a REST answer said it.
type Usage struct {
	REST        int            `json:"rest"`
	GraphQL     int            `json:"graphql"`
	NotModified int            `json:"not_modified"`
	Cached      int            `json:"cached"`
	ByKind      map[string]int `json:"by_kind,omitempty"`
	Limit       int            `json:"limit,omitempty"`
	Remaining   int            `json:"remaining"`
	Reset       time.Time      `json:"reset,omitzero"`
	Low         bool           `json:"low,omitempty"`
}

// NewMeter returns a meter on clock now (time.Now when nil), logging each
// hour's total and the slow-down to log (discarded when nil).
func NewMeter(now func() time.Time, log *slog.Logger) *Meter {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Meter{now: now, log: log}
}

// record counts one call, or one read answered from memory.
func (m *Meter) record(api, kind string, h hit) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.rollHour(now)
	c := call{at: now, api: api, kind: kind, hit: h}
	m.calls = append(m.prune(now), c)
	m.hour.add(c)
}

// rollHour logs the hour just ended, if one has, and starts the next.
func (m *Meter) rollHour(now time.Time) {
	if m.hourStart.IsZero() {
		m.hourStart = now
		return
	}
	if now.Sub(m.hourStart) < time.Hour {
		return
	}
	u := m.hour
	m.log.Info("GitHub calls in the last hour", "rest", u.REST, "graphql", u.GraphQL, "not_modified", u.NotModified,
		"cached", u.Cached, "by_kind", kindList(u.ByKind), "remaining", m.remaining, "limit", m.limit)
	m.hourStart, m.hour = now, Usage{}
}

// prune drops calls older than an hour.
func (m *Meter) prune(now time.Time) []call {
	i := 0
	for i < len(m.calls) && now.Sub(m.calls[i].at) >= time.Hour {
		i++
	}
	return m.calls[i:]
}

func (u *Usage) add(c call) {
	switch {
	case c.hit == hitCached:
		u.Cached++
		return
	case c.hit == hitNotModified:
		u.NotModified++
	case c.api == APIGraphQL:
		u.GraphQL++
	default:
		u.REST++
	}
	if u.ByKind == nil {
		u.ByKind = map[string]int{}
	}
	u.ByKind[c.api+" "+c.kind]++
}

// observe keeps the REST allowance a response's headers report. Search and
// GraphQL have allowances of their own, so only the core one is kept.
func (m *Meter) observe(r response) {
	if res := r.header("x-ratelimit-resource"); res != "" && res != "core" {
		return
	}
	limit, err1 := strconv.Atoi(r.header("x-ratelimit-limit"))
	remaining, err2 := strconv.Atoi(r.header("x-ratelimit-remaining"))
	reset, err3 := strconv.ParseInt(r.header("x-ratelimit-reset"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || limit <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if at := time.Unix(reset, 0); !at.Equal(m.reset) {
		m.lowSaid = false
	}
	m.limit, m.remaining, m.reset = limit, remaining, time.Unix(reset, 0)
	if m.lowLocked(m.now()) && !m.lowSaid {
		m.lowSaid = true
		m.log.Warn("GitHub API limit low; polling slows until it resets", "remaining", remaining, "limit", limit,
			"reset", m.reset.UTC().Format(time.RFC3339))
	}
}

// Low reports whether under a tenth of the REST allowance is left, and
// when it resets. It is false once the reset has passed.
func (m *Meter) Low() (bool, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lowLocked(m.now()), m.reset
}

func (m *Meter) lowLocked(now time.Time) bool {
	return m.limit > 0 && m.remaining*lowShare < m.limit && now.Before(m.reset)
}

// Usage is what the meter counted in the last hour.
func (m *Meter) Usage() Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.calls = m.prune(now)
	var u Usage
	for _, c := range m.calls {
		u.add(c)
	}
	u.Limit, u.Remaining, u.Reset, u.Low = m.limit, m.remaining, m.reset, m.lowLocked(now)
	return u
}

// LowNotice is what the inbox and epic page say while the REST allowance is
// low, with its reset in loc; empty while it is not.
func (m *Meter) LowNotice(loc *time.Location) string {
	low, reset := m.Low()
	if !low {
		return ""
	}
	return "GitHub API limit low, resets at " + reset.In(loc).Format("15:04")
}

func kindList(by map[string]int) string {
	parts := make([]string, 0, len(by))
	for _, k := range slices.Sorted(maps.Keys(by)) {
		parts = append(parts, k+"="+strconv.Itoa(by[k]))
	}
	return strings.Join(parts, " ")
}

// restKind names a REST path's endpoint without its numbers, commits and
// branches: "pulls/reviews" for repos/o/r/pulls/5/reviews, "repo" for the
// repository itself. A write is prefixed with its method.
func restKind(method, path string) string {
	path, _, _ = strings.Cut(path, "?")
	segs := strings.Split(path, "/")
	if len(segs) >= 3 && segs[0] == "repos" {
		segs = segs[3:]
	}
	var kind string
	switch {
	case len(segs) == 0 || segs[0] == "":
		kind = "repo"
	case len(segs) <= 2 || segs[0] == "rules" || segs[0] == "contents":
		kind = segs[0]
	default:
		kind = segs[0] + "/" + segs[len(segs)-1]
	}
	if method != "" && method != "GET" {
		kind = method + " " + kind
	}
	return kind
}
