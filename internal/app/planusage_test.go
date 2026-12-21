package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
)

// fakeUsage answers each /usage read with the next of its answers, the
// last again once they run out, and counts the reads.
type fakeUsage struct {
	mu      sync.Mutex
	answers []usageAnswer
	reads   int
}

type usageAnswer struct {
	weekly float64
	resets time.Time
	err    error
}

func (f *fakeUsage) read(now func() time.Time) func(context.Context) (claudecli.Probe, error) {
	return func(context.Context) (claudecli.Probe, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a := f.answers[min(f.reads, len(f.answers)-1)]
		f.reads++
		if a.err != nil {
			return claudecli.Probe{At: now(), Reason: a.err.Error()}, a.err
		}
		return claudecli.Probe{Known: true, Weekly: a.weekly, At: now(), ResetsAt: a.resets}, nil
	}
}

func (f *fakeUsage) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// clock is a time tests move by hand.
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

// readNow asks w for its reading and waits for any read that started.
func readNow(w *planWatch) planReading {
	w.Reading()
	w.wait()
	return w.Reading()
}

var nov28 = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func TestPlanReadingPastItsResetIsNotCurrent(t *testing.T) {
	t.Parallel()
	c := &clock{t: nov28}
	resets := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	f := &fakeUsage{answers: []usageAnswer{{weekly: 0.77, resets: resets}}}
	w := newPlanWatch(f.read(c.now), c.now)
	got := readNow(w)
	if got.Reading || got.Weekly != 0.77 || !got.At.Equal(nov28) || !got.ResetsAt.Equal(resets) {
		t.Fatalf("reading before the reset = %+v, want 77%% read now", got)
	}
	// The week resets on 29 Nov; on 2 Dec the 77% is last week's.
	c.add(4 * 24 * time.Hour)
	f.mu.Lock()
	f.answers = []usageAnswer{{err: errors.New("claude -p /usage: exit status 1")}}
	f.mu.Unlock()
	got = readNow(w)
	if !got.Reading || got.Weekly != 0 || !got.At.IsZero() {
		t.Errorf("reading past its reset = %+v, want no figure, being read", got)
	}
	if got.Failed == "" {
		t.Errorf("reading = %+v, want why the new read failed", got)
	}
}

func TestPlanIsReadAtMostEveryTenMinutesWhileAsked(t *testing.T) {
	t.Parallel()
	c := &clock{t: nov28}
	f := &fakeUsage{answers: []usageAnswer{{weekly: 0.38, resets: nov28.Add(72 * time.Hour)}}}
	w := newPlanWatch(f.read(c.now), c.now)
	if f.count() != 0 {
		t.Fatalf("reads before anything asked = %d, want 0", f.count())
	}
	if got := w.Reading(); !got.Reading {
		t.Errorf("the first reading = %+v, want being read", got)
	}
	w.wait()
	if f.count() != 1 {
		t.Fatalf("reads after the first ask = %d, want 1", f.count())
	}
	for range 5 {
		c.add(time.Minute)
		readNow(w)
	}
	c.add(4 * time.Minute) // nine minutes since the read
	readNow(w)
	if f.count() != 1 {
		t.Errorf("reads within ten minutes = %d, want 1", f.count())
	}
	c.add(time.Minute)
	got := readNow(w)
	if f.count() != 2 || !got.At.Equal(c.now()) {
		t.Errorf("after ten minutes: reads = %d, reading %+v; want a second read, taken now", f.count(), got)
	}
}

func TestAFailedPlanReadKeepsTheLastGoodOne(t *testing.T) {
	t.Parallel()
	c := &clock{t: nov28}
	f := &fakeUsage{answers: []usageAnswer{
		{weekly: 0.38, resets: nov28.Add(72 * time.Hour)},
		{err: errors.New("claude -p /usage: signal: killed")},
	}}
	w := newPlanWatch(f.read(c.now), c.now)
	readNow(w)
	c.add(15 * time.Minute)
	got := readNow(w)
	if got.Reading || got.Weekly != 0.38 || !got.At.Equal(nov28) {
		t.Errorf("after a failed read = %+v, want the 38%% read 15 minutes ago", got)
	}
	if got.Failed != "claude -p /usage: signal: killed" {
		t.Errorf("Failed = %q, want why the new read failed", got.Failed)
	}
}

// Two asks at once start one read.
func TestPlanReadsDoNotOverlap(t *testing.T) {
	t.Parallel()
	c := &clock{t: nov28}
	release := make(chan struct{})
	var reads int
	var mu sync.Mutex
	w := newPlanWatch(func(context.Context) (claudecli.Probe, error) {
		mu.Lock()
		reads++
		mu.Unlock()
		<-release
		return claudecli.Probe{Known: true, Weekly: 0.5, At: c.now()}, nil
	}, c.now)
	w.Reading()
	c.add(11 * time.Minute)
	w.Reading()
	close(release)
	w.wait()
	if reads != 1 {
		t.Errorf("reads = %d, want 1", reads)
	}
}
