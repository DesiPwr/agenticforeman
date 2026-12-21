package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// conductor records what a worker sends it.
type conductor struct {
	mu     sync.Mutex
	beats  int
	away   []string
	tests  int
	asked  int
	answer workerproto.CheckInAnswer
	fail   error
}

func (c *conductor) CheckIn(context.Context, workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.beats++
	return c.answer, c.fail
}

func (c *conductor) GoingAway(_ context.Context, g workerproto.GoingAway) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.away = append(c.away, g.Why)
	return nil
}

func (c *conductor) SelfTest(context.Context, workerproto.SelfTest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tests++
	return nil
}

func (c *conductor) Publish(context.Context, workerproto.Publish) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	return c.fail
}

func (c *conductor) seen() (int, []string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.beats, append([]string(nil), c.away...), c.tests
}

// The loop checks in, passes on word of sleep at once, and says the
// machine is stopping when it ends.
func TestCheckInsRunSaysWhenTheMachineSleepsAndStops(t *testing.T) {
	t.Parallel()
	c := &conductor{}
	ci := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: c, Every: 10 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	sleep := make(chan string)
	done := make(chan struct{})
	go func() { ci.Run(ctx, sleep); close(done) }()
	sleep <- "the lid is closing"
	sleep <- ""
	for beats, _, _ := c.seen(); beats < 2; beats, _, _ = c.seen() {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if _, away, _ := c.seen(); len(away) != 2 || away[0] != "the lid is closing" || !strings.Contains(away[1], "stopping") {
		t.Errorf("going away = %q; want the lid, then stopping", away)
	}
}

// A paused answer stops the worker asking and runs its self-test, at most
// once per interval; the same lease is dropped once.
func TestCheckInsActOnAPausedAnswer(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	c := &conductor{answer: workerproto.CheckInAnswer{Paused: "Docker does not answer", SelfTest: true,
		Drop: []workerproto.LeaseRevoked{{Lease: "L1", Ticket: "DEV-1"}}}}
	drops := 0
	ci := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: c, Now: func() time.Time { return now },
		Test: func(context.Context) []workerproto.Check { return nil }, Drop: func(context.Context, workerproto.LeaseRevoked) { drops++ }})
	for range 3 {
		if err := ci.Once(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if ok, why := ci.MayAsk(context.Background()); ok || !strings.Contains(why, "Docker") {
		t.Errorf("MayAsk = %v %q; want no, naming Docker", ok, why)
	}
	if _, _, tests := c.seen(); tests != 1 || drops != 1 {
		t.Errorf("self-tests %d, drops %d; want 1 and 1", tests, drops)
	}
	if ci.Name() == "" {
		t.Error("the check-ins have no name")
	}
}

// A worker publishes only with the conductor's yes: a lease it was told to
// drop is refused without asking, a conductor that declines is a refusal
// at once, and one it cannot reach is asked again until the patience
// passes, then a refusal.
func TestMayPublishNeedsTheConductorsYes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := &conductor{answer: workerproto.CheckInAnswer{Drop: []workerproto.LeaseRevoked{{Lease: "L0", Ticket: "DEV-1"}}}}
	ci := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: c, Every: 10 * time.Millisecond, Patience: 100 * time.Millisecond})
	if err := ci.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ci.MayPublish(ctx, "L0", workerproto.PublishBranch); !errors.Is(err, ErrNotHeld) || c.asked != 0 {
		t.Errorf("publish a dropped lease = %v, asked %d; want refused without asking", err, c.asked)
	}
	if err := ci.MayPublish(ctx, "L1", workerproto.PublishPullRequest); err != nil {
		t.Errorf("publish a held lease = %v; want allowed", err)
	}
	for _, tt := range []struct {
		name     string
		fail     error
		moreThan int
	}{
		{"declined", fmt.Errorf("%w publish: 409: not held", ErrDeclined), 0},
		{"out of reach", errors.New("connection refused"), 1},
	} {
		c.mu.Lock()
		c.fail, c.asked = tt.fail, 0
		c.mu.Unlock()
		err := ci.MayPublish(ctx, "L1", workerproto.PublishBranch)
		c.mu.Lock()
		asked := c.asked
		c.mu.Unlock()
		if err == nil || (tt.moreThan == 0) != (asked == 1) || asked <= tt.moreThan {
			t.Errorf("%s: publish = %v after %d asks; want refused, asked once when declined and again when out of reach", tt.name, err, asked)
		}
	}
}

// A check-in that cannot reach the conductor says so.
func TestCheckInsReportAFailedCheckIn(t *testing.T) {
	t.Parallel()
	c := &conductor{fail: errors.New("connection refused")}
	if err := NewCheckIns(CheckInsConfig{Conductor: c}).Once(context.Background()); err == nil {
		t.Error("a failed check-in reported no error")
	}
}

// slowConductor answers each call after wait of real time, or with its
// context's error when that ends first.
type slowConductor struct {
	conductor
	wait time.Duration
}

func (s *slowConductor) slow(ctx context.Context) error {
	select {
	case <-time.After(s.wait):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("the slow conductor's answer: %w", ctx.Err())
	}
}

func (s *slowConductor) CheckIn(ctx context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	if err := s.slow(ctx); err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	return s.conductor.CheckIn(ctx, hb)
}

func (s *slowConductor) GoingAway(ctx context.Context, g workerproto.GoingAway) error {
	if err := s.slow(ctx); err != nil {
		return err
	}
	return s.conductor.GoingAway(ctx, g)
}

func (s *slowConductor) SelfTest(ctx context.Context, st workerproto.SelfTest) error {
	if err := s.slow(ctx); err != nil {
		return err
	}
	return s.conductor.SelfTest(ctx, st)
}

func (s *slowConductor) Publish(ctx context.Context, p workerproto.Publish) error {
	if err := s.slow(ctx); err != nil {
		return err
	}
	return s.conductor.Publish(ctx, p)
}

// Each ask to publish is limited by the config's Timeout too, so a worker
// on a test's clock is never cut off mid-ask by a loaded machine's real
// time, and asks again until the patience passes, which stays real time.
func TestMayPublishLimitsEachAskWithTheConfiguredTimeout(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var asked []time.Duration
	open := func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, d)
		return context.WithCancel(ctx)
	}
	slow := &slowConductor{wait: 50 * time.Millisecond}
	c := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: slow, Every: time.Millisecond, Timeout: open, Patience: time.Minute})
	if err := c.MayPublish(context.Background(), "L1", workerproto.PublishBranch); err != nil {
		t.Fatalf("an ask slower than Every in real time failed under the configured timeout: %v", err)
	}
	mu.Lock()
	got := slices.Clone(asked)
	mu.Unlock()
	if !slices.Equal(got, []time.Duration{time.Millisecond}) {
		t.Errorf("Timeout asked for %v; want Every (1ms) once", got)
	}

	ended := func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, cancel
	}
	c = NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: slow, Every: time.Millisecond, Timeout: ended, Patience: 50 * time.Millisecond})
	if err := c.MayPublish(context.Background(), "L1", workerproto.PublishBranch); !errors.Is(err, context.Canceled) {
		t.Errorf("an ask whose Timeout ended returned %v; want that context's error", err)
	}
}

// A call's time limit is the config's Timeout when it gives one, so a
// worker on a test's clock is never cut off by a slow machine's real
// time, and the call ends when that Timeout's context does.
func TestCheckInsLimitEachCallWithTheConfiguredTimeout(t *testing.T) {
	t.Parallel()
	calls := []struct {
		name  string
		call  func(context.Context, *CheckIns) error
		calls int
	}{
		{"check-in and self-test report", func(ctx context.Context, c *CheckIns) error { return c.Once(ctx) }, 2},
		{"going away", func(ctx context.Context, c *CheckIns) error { return c.Away(ctx, "lid") }, 1},
	}
	test := func(context.Context) []workerproto.Check { return nil }
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var asked []time.Duration
			open := func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, d)
				return context.WithCancel(ctx)
			}
			slow := &slowConductor{wait: 50 * time.Millisecond}
			slow.answer = workerproto.CheckInAnswer{SelfTest: true}
			c := NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: slow, Every: time.Millisecond, Timeout: open, Test: test})
			if err := tc.call(context.Background(), c); err != nil {
				t.Fatalf("a call slower than Every in real time failed under the configured timeout: %v", err)
			}
			mu.Lock()
			got := slices.Clone(asked)
			mu.Unlock()
			if len(got) != tc.calls || slices.ContainsFunc(got, func(d time.Duration) bool { return d != time.Millisecond }) {
				t.Errorf("Timeout asked for %v; want Every (1ms) once for each of %d calls", got, tc.calls)
			}

			ended := func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(ctx)
				cancel()
				return ctx, cancel
			}
			c = NewCheckIns(CheckInsConfig{Machine: "ann-mbp", Conductor: slow, Every: time.Hour, Timeout: ended, Test: test})
			if err := tc.call(context.Background(), c); !errors.Is(err, context.Canceled) {
				t.Errorf("a call whose Timeout ended returned %v; want that context's error", err)
			}
		})
	}
}
