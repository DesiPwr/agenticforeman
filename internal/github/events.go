package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Event kinds the source emits, as they go into the hub's event stream.
const (
	EventApproved         = "pr_approved"
	EventChangesRequested = "pr_changes_requested"
	EventChecksCompleted  = "checks_completed"
	EventMerged           = "pr_merged"
	EventClosed           = "pr_closed"
)

// Watch is a ticket's open pull request to follow.
type Watch struct {
	Key string
	PR  int
}

// Event is one change seen on a watched pull request. Subject is the
// ticket key.
type Event struct {
	Kind    string
	Subject string
	Body    string
}

// Source turns polls of GitHub's REST API into events. Each poll asks
// conditionally (see getJSON), so an unchanged pull request costs nothing
// against the rate limit. It remembers what it last reported for each pull
// request and emits only changes.
type Source struct {
	c    *Client
	seen map[int]snapshot
}

type snapshot struct {
	state      State
	approved   bool
	changes    bool
	checksDone string // head commit whose completed checks were reported
}

// NewSource returns a source polling through c.
func NewSource(c *Client) *Source { return &Source{c: c, seen: map[int]snapshot{}} }

// Poll reads each watched pull request once and returns what changed since
// the last poll. A rate limit ends the poll at once and is returned, so the
// caller waits before asking again; other failures skip that pull request
// and are returned together.
func (s *Source) Poll(ctx context.Context, watches []Watch) ([]Event, error) {
	var out []Event
	var errs []error
	for _, w := range watches {
		evs, err := s.pollOne(ctx, w)
		out = append(out, evs...)
		if errors.Is(err, ErrRateLimited) {
			return out, fmt.Errorf("poll %s: %w", w.Key, err)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("poll %s: %w", w.Key, err))
		}
	}
	return out, errors.Join(errs...)
}

func (s *Source) pollOne(ctx context.Context, w Watch) ([]Event, error) {
	prev := s.seen[w.PR]
	cur := prev
	p, err := s.c.Pull(ctx, w.PR)
	if err != nil {
		return nil, err
	}
	cur.state = p.State
	var out []Event
	ev := func(kind, body string) { out = append(out, Event{Kind: kind, Subject: w.Key, Body: body}) }
	switch {
	case p.State == Merged && prev.state != Merged:
		ev(EventMerged, fmt.Sprintf("pull request %d merged as %s", w.PR, p.MergeCommit))
	case p.State == Closed && prev.state != Closed:
		ev(EventClosed, fmt.Sprintf("pull request %d closed without merging", w.PR))
	}
	if p.State != Open {
		s.seen[w.PR] = cur
		return out, nil
	}
	a, err := s.c.Reviews(ctx, w.PR)
	if err != nil {
		return out, err
	}
	cur.approved, cur.changes = a.Approved(), len(a.ChangesRequested) > 0
	if cur.approved && !prev.approved {
		ev(EventApproved, fmt.Sprintf("pull request %d approved by %s", w.PR, strings.Join(a.Approvers, ", ")))
	}
	if cur.changes && !prev.changes {
		ev(EventChangesRequested, fmt.Sprintf("pull request %d: changes requested by %s", w.PR, strings.Join(a.ChangesRequested, ", ")))
	}
	ch, err := s.c.Checks(ctx, p.HeadSHA)
	if err != nil {
		// Keep what was read, so the review events are not sent twice.
		s.seen[w.PR] = cur
		return out, err
	}
	if ch.Completed() && prev.checksDone != p.HeadSHA {
		cur.checksDone = p.HeadSHA
		verdict := "passed"
		if !ch.Passed() {
			verdict = "failed: " + strings.Join(ch.Failing, ", ")
		}
		ev(EventChecksCompleted, fmt.Sprintf("checks on pull request %d (%s) %s", w.PR, p.HeadSHA, verdict))
	}
	s.seen[w.PR] = cur
	return out, nil
}

// Sink receives events, such as the hub's event stream.
type Sink interface {
	Emit(ctx context.Context, e Event) error
}

// Watcher lists the pull requests to follow now.
type Watcher func(ctx context.Context) ([]Watch, error)

// RunConfig paces Run. Interval is the wait between polls. After a rate
// limit the wait doubles from twice the interval, up to MaxBackoff (default
// 30 minutes), and is never shorter than the wait GitHub asked for.
type RunConfig struct {
	Interval   time.Duration
	MaxBackoff time.Duration
	Log        *slog.Logger                                     // optional
	Sleep      func(ctx context.Context, d time.Duration) error // default a timer
}

// Run polls now and then once every interval until ctx ends, sending each
// event to sink. An event reaches the sink within one interval of the change
// on GitHub, unless GitHub is limiting requests.
func (s *Source) Run(ctx context.Context, cfg RunConfig, watched Watcher, sink Sink) error {
	if cfg.Interval <= 0 {
		return errors.New("github events: an interval is required")
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Minute
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleep
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	limited := 0
	for {
		retry, err := s.once(ctx, watched, sink, log)
		if err != nil {
			limited++
			log.Warn("GitHub rate limit; backing off", "err", err)
		} else {
			limited = 0
		}
		wait := cfg.next(retry, limited)
		if low, reset := s.c.meter.Low(); low {
			wait = slowWait(wait, reset.Sub(s.c.now()))
		}
		if err := cfg.Sleep(ctx, wait); err != nil {
			return fmt.Errorf("github events: %w", err)
		}
	}
}

// once polls and emits. Its error is only a rate limit, with GitHub's wait;
// anything else is logged and the next poll tries again.
func (s *Source) once(ctx context.Context, watched Watcher, sink Sink, log *slog.Logger) (time.Duration, error) {
	watches, err := watched(ctx)
	if err != nil {
		log.Warn("list pull requests to watch", "err", err)
		return 0, nil
	}
	evs, err := s.Poll(ctx, watches)
	for _, e := range evs {
		if err := sink.Emit(ctx, e); err != nil {
			log.Warn("record GitHub event", "kind", e.Kind, "ticket", e.Subject, "err", err)
		}
	}
	var rl *RateLimitError
	if errors.As(err, &rl) {
		return rl.RetryAfter, err
	}
	if err != nil {
		log.Warn("poll GitHub", "err", err)
	}
	return 0, nil
}

// next is the wait before the next poll, after limited rate limits in a row.
func (cfg RunConfig) next(retry time.Duration, limited int) time.Duration {
	if limited == 0 {
		return cfg.Interval
	}
	wait := cfg.Interval
	for i := 0; i < limited && wait < cfg.MaxBackoff; i++ {
		wait *= 2
	}
	return max(min(wait, cfg.MaxBackoff), retry)
}

// lowPoll is the slowest afm polls while the REST allowance is low: about
// a dozen polls an hour, which the tenth left easily covers.
const lowPoll = 5 * time.Minute

// slowWait is the wait before the next poll while the allowance is low and
// resets in untilReset: lowPoll, but never past the reset, nor shorter than
// wait.
func slowWait(wait, untilReset time.Duration) time.Duration {
	return max(wait, min(lowPoll, untilReset))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // Run wraps
	}
}
