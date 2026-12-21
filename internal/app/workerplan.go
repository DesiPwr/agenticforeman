package app

import (
	"context"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// workerSource is what a worker that afm worker connect runs reads beyond
// the machine for its reports: its plan usage, read as the
// conductor reads its own, by `claude -p /usage` on the owner's login
// every ten minutes, so the figures mean the same on every machine. It
// builds no ticket itself, so it has no agents, stacks or stack peak.
type workerSource struct {
	plan *planWatch
}

func newWorkerSource(probe func(ctx context.Context) (claudecli.Probe, error)) workerSource {
	return workerSource{plan: newPlanWatch(probe, time.Now)}
}

// Sample is the plan usage as last read. Before the first read is done it
// waits for it, so the first report carries a figure; the probe bounds
// itself, and this runs on the reports' own goroutine. A read that failed
// leaves the figure unknown, which the report sends as 0.
func (s workerSource) Sample(context.Context) (resources.Sample, error) {
	now := time.Now()
	r := s.plan.Reading()
	if r.Reading && r.Failed == "" {
		s.plan.wait()
		r = s.plan.Reading()
	}
	return resources.Sample{At: now, Plan: withReading(nil, r, now)}, nil
}

// StackPeak is none: a worker measures its stacks as it builds them.
func (workerSource) StackPeak(context.Context) int64 { return 0 }
