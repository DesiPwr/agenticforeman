package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// planReading is the server's own reading of the plan's weekly usage, as
// GET /resources shows it. Reading is true when there is no current figure:
// none has been read yet, or the week the last one was for has reset. Failed
// is why the latest read failed, when it did; a figure is then the last
// good one, as old as At says.
type planReading struct {
	Weekly   float64
	At       time.Time
	ResetsAt time.Time
	Reading  bool
	Failed   string
}

// planWatch reads plan usage with `claude -p /usage`, the probe runs use,
// whenever it is asked and the last read is ten minutes old, whether or not
// a run is going. The server's own reading is what the UI shows, so two
// servers on one account agree, and an idle server's figure is never one a
// past run left behind.
type planWatch struct {
	read  func(ctx context.Context) (claudecli.Probe, error)
	now   func() time.Time
	every time.Duration

	mu     sync.Mutex
	good   claudecli.Probe // the last read that worked
	tried  time.Time       // when the last read started
	failed string          // why the last read failed; empty when it worked
	busy   bool
	wg     sync.WaitGroup
}

func newPlanWatch(read func(ctx context.Context) (claudecli.Probe, error), now func() time.Time) *planWatch {
	return &planWatch{read: read, now: now, every: capacity.DefaultProbeEvery}
}

// Reading is the latest reading, and starts a read in the background when
// one is due, so a slow or hung CLI never holds up the request that asked.
func (w *planWatch) Reading() planReading {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	if w.due(now) {
		w.start(now)
	}
	out := planReading{Failed: w.failed}
	if !w.good.Known || w.reset(now) {
		out.Reading = true
		return out
	}
	out.Weekly, out.At, out.ResetsAt = w.good.Weekly, w.good.At, w.good.ResetsAt
	return out
}

// due says whether a read should start: none is running, and none has been
// tried in the last ten minutes, unless the week has reset since the last
// try, when last week's figure would otherwise stand for up to ten minutes.
func (w *planWatch) due(now time.Time) bool {
	switch {
	case w.busy:
		return false
	case w.tried.IsZero(), now.Sub(w.tried) >= w.every:
		return true
	}
	return w.reset(now) && w.tried.Before(w.good.ResetsAt)
}

// reset says whether the week the last good figure was for has reset. A
// figure whose reset the CLI did not say is taken as current.
func (w *planWatch) reset(now time.Time) bool {
	return !w.good.ResetsAt.IsZero() && !now.Before(w.good.ResetsAt)
}

// start reads in the background. The read is not tied to the request that
// asked: the probe bounds itself, and its figure serves every later ask.
func (w *planWatch) start(now time.Time) {
	w.busy, w.tried = true, now
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		p, err := w.read(context.Background())
		w.mu.Lock()
		defer w.mu.Unlock()
		w.busy = false
		if err != nil {
			w.failed = err.Error()
			return
		}
		w.good, w.failed = p, ""
	}()
}

// wait returns once no read is running.
func (w *planWatch) wait() { w.wg.Wait() }

// probeUsage reads plan usage with the operator's own Claude CLI and the
// pack's rules and plugins, as a run's probe does.
func probeUsage(p pack.Pack) func(ctx context.Context) (claudecli.Probe, error) {
	return func(ctx context.Context) (claudecli.Probe, error) {
		r, err := claudecli.New(runnerConfig("", intakeTimeCap, intakeUsageMax, p))
		if err != nil {
			return claudecli.Probe{}, fmt.Errorf("plan usage: %w", err)
		}
		return r.ProbeUsage(ctx) //nolint:wrapcheck // the probe's errors name the command
	}
}

// withReading is a sample's plan usage with the server's own reading in
// place of the weekly figure the run last saw, and each window the run
// reported as it stands now: one that has reset since has no figure.
func withReading(sampled *resources.PlanUsage, r planReading, now time.Time) *resources.PlanUsage {
	out := &resources.PlanUsage{Current: r.Weekly, Weekly: r.Weekly, Windows: []resources.PlanWindow{},
		At: r.At, ResetsAt: r.ResetsAt, Reading: r.Reading, Failed: r.Failed}
	if sampled == nil {
		return out
	}
	for _, w := range sampled.Windows {
		if w.Used != nil && !w.ResetsAt.After(now) {
			w.Used = nil
		}
		if w.Used != nil {
			out.Current = max(out.Current, *w.Used)
		}
		out.Windows = append(out.Windows, w)
	}
	return out
}
