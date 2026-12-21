package notify

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Gap is the least time between two posts to one webhook: Slack and Google
// Chat take about one message a second.
const Gap = time.Second

// retries is how many times a message a webhook answered 429 to is posted
// again before it is given up.
const retries = 3

// Message is text for the webhook at Hook. Key names it, so one message
// is queued once; Done, when set, is told how its post ended.
type Message struct {
	Hook, Key, Text string
	Done            func(err error)
}

// Pacer posts messages to each webhook one at a time, at most one a Gap,
// queuing the rest, and posts one again after a 429's Retry-After. Sending
// never waits on a post.
type Pacer struct {
	post  func(ctx context.Context, hook, text string) error
	sleep func(ctx context.Context, d time.Duration) error

	mu      sync.Mutex
	queues  map[string][]Message // by webhook; present while it is drained
	pending map[string]bool      // messages queued or being posted
	wg      sync.WaitGroup
}

// NewPacer paces post. sleep waits a while or until ctx ends; nil waits on
// a timer.
func NewPacer(post func(ctx context.Context, hook, text string) error, sleep func(ctx context.Context, d time.Duration) error) *Pacer {
	if sleep == nil {
		sleep = timerSleep
	}
	return &Pacer{post: post, sleep: sleep, queues: map[string][]Message{}, pending: map[string]bool{}}
}

func timerSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // the caller's own context
	case <-t.C:
		return nil
	}
}

// Send queues m and returns at once; false means m's key was already
// queued or being posted. Its webhook's queue is posted until ctx ends.
func (p *Pacer) Send(ctx context.Context, m Message) bool {
	k := pendingKey(m)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending[k] {
		return false
	}
	p.pending[k] = true
	q, draining := p.queues[m.Hook]
	p.queues[m.Hook] = append(q, m)
	if !draining {
		p.wg.Add(1)
		go p.drain(ctx, m.Hook)
	}
	return true
}

// Wait returns once every queue is empty and its last post told.
func (p *Pacer) Wait() { p.wg.Wait() }

func pendingKey(m Message) string { return m.Hook + "\x00" + m.Key }

// drain posts hook's queue in turn, a Gap apart, and ends a Gap after the
// last, so a message sent then still waits its Gap.
func (p *Pacer) drain(ctx context.Context, hook string) {
	defer p.wg.Done()
	for {
		p.mu.Lock()
		q := p.queues[hook]
		if len(q) == 0 {
			delete(p.queues, hook)
			p.mu.Unlock()
			return
		}
		m := q[0]
		p.queues[hook] = q[1:]
		p.mu.Unlock()
		err := p.deliver(ctx, m)
		if m.Done != nil {
			m.Done(err)
		}
		// Told first, then forgotten, so a sender that finds it gone finds
		// how it ended recorded.
		p.mu.Lock()
		delete(p.pending, pendingKey(m))
		p.mu.Unlock()
		_ = p.sleep(ctx, Gap)
	}
}

// deliver posts m, and again after each 429's Retry-After up to retries
// times.
func (p *Pacer) deliver(ctx context.Context, m Message) error {
	for try := 0; ; try++ {
		if err := ctx.Err(); err != nil {
			return err //nolint:wrapcheck // the caller's own context
		}
		err := p.post(ctx, m.Hook, m.Text)
		var rl *RateLimitError
		if err == nil || try == retries || !errors.As(err, &rl) {
			return err
		}
		if err := p.sleep(ctx, max(rl.RetryAfter, Gap)); err != nil {
			return err
		}
	}
}
