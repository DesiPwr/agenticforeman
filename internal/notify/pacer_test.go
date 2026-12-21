package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock whose sleeps pass at once and move it on.
type fakeClock struct {
	mu  sync.Mutex
	now time.Duration
}

func (c *fakeClock) sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += d
	return nil
}

func (c *fakeClock) at() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// hook records each post to it, by fake time, and answers with answers in
// turn, then nil.
type hook struct {
	clock   *fakeClock
	mu      sync.Mutex
	posts   []string
	times   []time.Duration
	answers []error
}

func (h *hook) post(_ context.Context, url, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.posts = append(h.posts, url+" "+text)
	h.times = append(h.times, h.clock.at())
	if len(h.answers) == 0 {
		return nil
	}
	err := h.answers[0]
	h.answers = h.answers[1:]
	return err
}

func newHook(answers ...error) (*hook, *Pacer) {
	h := &hook{clock: &fakeClock{}, answers: answers}
	return h, NewPacer(h.post, h.clock.sleep)
}

func TestFiveMessagesToOneWebhookArePostedASecondApart(t *testing.T) {
	t.Parallel()
	h, p := newHook()
	ctx := context.Background()
	var mu sync.Mutex
	var done []error
	for i := range 5 {
		ok := p.Send(ctx, Message{Hook: "https://chat.example/a", Key: fmt.Sprint(i), Text: fmt.Sprint("pr ", i),
			Done: func(err error) { mu.Lock(); done = append(done, err); mu.Unlock() }})
		if !ok {
			t.Fatalf("message %d refused", i)
		}
	}
	p.Wait()
	want := []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	if !slices.Equal(h.times, want) {
		t.Fatalf("posted at %v, want %v", h.times, want)
	}
	if len(done) != 5 || slices.ContainsFunc(done, func(err error) bool { return err != nil }) {
		t.Fatalf("done %v, want five successes", done)
	}
}

func TestEachWebhookIsPacedOnItsOwn(t *testing.T) {
	t.Parallel()
	bPosted := make(chan struct{})
	p := NewPacer(func(_ context.Context, hook, _ string) error {
		if hook == "https://chat.example/b" {
			close(bPosted)
			return nil
		}
		// a's post ends only once b's is made, so b did not queue behind it.
		select {
		case <-bPosted:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("b waited behind a")
		}
	}, (&fakeClock{}).sleep)
	ctx := context.Background()
	var aErr error
	p.Send(ctx, Message{Hook: "https://chat.example/a", Key: "a", Text: "x", Done: func(err error) { aErr = err }})
	p.Send(ctx, Message{Hook: "https://chat.example/b", Key: "b", Text: "y"})
	p.Wait()
	if aErr != nil {
		t.Fatal(aErr)
	}
}

func TestAMessageAlreadyQueuedIsNotQueuedTwice(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	var mu sync.Mutex
	var posts int
	p := NewPacer(func(context.Context, string, string) error {
		<-release
		mu.Lock()
		posts++
		mu.Unlock()
		return nil
	}, (&fakeClock{}).sleep)
	ctx := context.Background()
	if !p.Send(ctx, Message{Hook: "https://h", Key: "k", Text: "x"}) {
		t.Fatal("first send refused")
	}
	if p.Send(ctx, Message{Hook: "https://h", Key: "k", Text: "x"}) {
		t.Fatal("the same key was queued twice")
	}
	close(release)
	p.Wait()
	if posts != 1 {
		t.Fatalf("posted %d times, want once", posts)
	}
	if !p.Send(ctx, Message{Hook: "https://h", Key: "k", Text: "x"}) {
		t.Fatal("once posted, the key can be sent again")
	}
	p.Wait()
}

func TestA429IsRetriedAfterItsRetryAfter(t *testing.T) {
	t.Parallel()
	h, p := newHook(&RateLimitError{RetryAfter: 7 * time.Second})
	got := errors.New("not done")
	p.Send(context.Background(), Message{Hook: "https://h", Key: "k", Text: "x", Done: func(err error) { got = err }})
	p.Wait()
	if want := []time.Duration{0, 7 * time.Second}; !slices.Equal(h.times, want) {
		t.Fatalf("posted at %v, want %v", h.times, want)
	}
	if got != nil {
		t.Fatalf("done with %v, want success", got)
	}
}

func TestA429KeepsTheMessagesBehindItWaiting(t *testing.T) {
	t.Parallel()
	h, p := newHook(&RateLimitError{RetryAfter: 3 * time.Second})
	ctx := context.Background()
	p.Send(ctx, Message{Hook: "https://h", Key: "a", Text: "a"})
	p.Send(ctx, Message{Hook: "https://h", Key: "b", Text: "b"})
	p.Wait()
	if want := []time.Duration{0, 3 * time.Second, 4 * time.Second}; !slices.Equal(h.times, want) {
		t.Fatalf("posted at %v, want %v", h.times, want)
	}
}

func TestA429IsRetriedThreeTimesThenGivenUp(t *testing.T) {
	t.Parallel()
	limited := &RateLimitError{RetryAfter: 5 * time.Second}
	h, p := newHook(limited, limited, limited, limited, limited)
	var calls int
	var got error
	p.Send(context.Background(), Message{Hook: "https://h", Key: "k", Text: "x", Done: func(err error) { calls++; got = err }})
	p.Wait()
	if len(h.posts) != 4 {
		t.Fatalf("posted %d times, want the first and three retries", len(h.posts))
	}
	var rl *RateLimitError
	if calls != 1 || !errors.As(got, &rl) {
		t.Fatalf("done %d times with %v, want once with the 429", calls, got)
	}
}

func TestAnotherFailureIsNotRetried(t *testing.T) {
	t.Parallel()
	h, p := newHook(errors.New("the webhook answered 403 Forbidden"))
	var got error
	p.Send(context.Background(), Message{Hook: "https://h", Key: "k", Text: "x", Done: func(err error) { got = err }})
	p.Wait()
	if len(h.posts) != 1 || got == nil {
		t.Fatalf("posted %d times, done with %v; want once, failed", len(h.posts), got)
	}
}

func TestAStoppedContextEndsTheQueue(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var mu sync.Mutex
	var errs []error
	p := NewPacer(func(context.Context, string, string) error { return nil }, nil)
	for _, k := range []string{"a", "b"} {
		p.Send(ctx, Message{Hook: "https://h", Key: k, Text: k, Done: func(err error) { mu.Lock(); errs = append(errs, err); mu.Unlock() }})
	}
	p.Wait()
	if len(errs) != 2 || !errors.Is(errs[1], context.Canceled) {
		t.Fatalf("done with %v, want the second stopped", errs)
	}
}
