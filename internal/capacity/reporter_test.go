package capacity

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

type reportClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *reportClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *reportClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// Real clock readings carry Go's monotonic reading, which on macOS and
// Linux stops while the machine sleeps, so a gap measured by it reads about
// one interval after a real sleep. The reporter measures the gap between
// readings by the wall clock: here every time comes from time.Now, so has
// a monotonic reading, and what the reporter keeps and sends must not.
func TestReporterMeasuresSleepByTheWallClock(t *testing.T) {
	t.Parallel()
	c := &reportClock{at: time.Now()}
	if !strings.Contains(c.Now().String(), "m=") {
		t.Fatal("time.Now has no monotonic reading here, so this test proves nothing")
	}
	var sent []workerproto.Resources
	r := &Reporter{
		Every: 30 * time.Second, Now: c.Now,
		Read: func(context.Context) (*workerproto.Resources, error) {
			return &workerproto.Resources{Machine: "ann-mbp"}, nil
		},
		Send: func(_ context.Context, m *workerproto.Resources) error {
			sent = append(sent, *m)
			return nil
		},
	}
	ctx := context.Background()
	for _, gap := range []time.Duration{0, 30 * time.Second, 10 * time.Minute} {
		c.add(gap)
		if err := r.Once(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if sent[2].WokeAt.IsZero() {
		t.Fatal("ten minutes between readings was not taken as a sleep")
	}
	for i, s := range sent {
		for name, at := range map[string]time.Time{"At": s.At, "WokeAt": s.WokeAt} {
			if strings.Contains(at.String(), "m=") {
				t.Errorf("report %d's %s %v carries a monotonic reading, which stops while the machine sleeps", i, name, at)
			}
		}
	}
	if strings.Contains(r.last.String(), "m=") {
		t.Errorf("the reporter compares readings by %v, a monotonic reading", r.last)
	}
}

func TestReporterSendsRoundTripAndWake(t *testing.T) {
	t.Parallel()
	c := &reportClock{at: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	var sent []workerproto.Resources
	r := &Reporter{
		Every: 30 * time.Second, Now: c.Now,
		Read: func(context.Context) (*workerproto.Resources, error) {
			return &workerproto.Resources{Machine: "ann-mbp", MemoryFreeMB: 4096}, nil
		},
		Send: func(_ context.Context, m *workerproto.Resources) error {
			sent = append(sent, *m)
			c.add(40 * time.Millisecond) // the conductor takes 40 ms to answer
			return nil
		},
	}
	ctx := context.Background()
	if err := r.Once(ctx); err != nil {
		t.Fatal(err)
	}
	c.add(30 * time.Second)
	if err := r.Once(ctx); err != nil {
		t.Fatal(err)
	}
	c.add(10 * time.Minute) // the lid was shut
	woke := c.Now()
	if err := r.Once(ctx); err != nil {
		t.Fatal(err)
	}
	c.add(30 * time.Second)
	if err := r.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 4 {
		t.Fatalf("sent %d reports; want 4", len(sent))
	}
	if sent[0].RoundTripMS != 0 || sent[1].RoundTripMS != 40 {
		t.Errorf("round trips %d, %d; want 0 then 40", sent[0].RoundTripMS, sent[1].RoundTripMS)
	}
	if !sent[0].At.Equal(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("first report at %v; want the time it was read", sent[0].At)
	}
	if !sent[1].WokeAt.IsZero() || !sent[2].WokeAt.Equal(woke) || !sent[3].WokeAt.Equal(woke) {
		t.Errorf("woke at %v, %v, %v; want none, then %v kept", sent[1].WokeAt, sent[2].WokeAt, sent[3].WokeAt, woke)
	}
}

func TestReporterSaysWhyAReportFailed(t *testing.T) {
	t.Parallel()
	read := &Reporter{Read: func(context.Context) (*workerproto.Resources, error) { return nil, errors.New("no ps") },
		Send: func(context.Context, *workerproto.Resources) error { return nil }}
	if err := read.Once(context.Background()); err == nil {
		t.Error("a failed read was sent")
	}
	send := &Reporter{Read: func(context.Context) (*workerproto.Resources, error) { return &workerproto.Resources{}, nil },
		Send: func(context.Context, *workerproto.Resources) error { return errors.New("conductor down") }}
	if err := send.Once(context.Background()); err == nil {
		t.Error("a failed send was not said")
	}
}

func TestReporterRunsEveryInterval(t *testing.T) {
	t.Parallel()
	got := make(chan struct{}, 10)
	r := &Reporter{Every: time.Millisecond,
		Read: func(context.Context) (*workerproto.Resources, error) { return &workerproto.Resources{}, nil },
		Send: func(context.Context, *workerproto.Resources) error { got <- struct{}{}; return nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	for range 3 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("the reporter stopped sending")
		}
	}
	cancel()
	<-done
	if DefaultReportEvery != 30*time.Second {
		t.Errorf("DefaultReportEvery = %v; want about every 30 seconds", DefaultReportEvery)
	}
}
