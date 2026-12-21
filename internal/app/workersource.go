package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Sample is this server's agents, stacks and plan usage, for its reports
// as a worker: its own plan reading, as GET /resources shows it,
// with each running run's latest sample's agents and stacks.
func (b *backend) Sample(ctx context.Context) (resources.Sample, error) {
	now := time.Now()
	reading := b.planUsage.Reading()
	out := resources.Sample{At: now, Plan: withReading(nil, reading, now)}
	runs, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return resources.Sample{}, fmt.Errorf("list the running runs: %w", err)
	}
	for _, r := range runs {
		s, ok, err := b.latestSample(ctx, r.ID)
		if err != nil {
			return resources.Sample{}, err
		}
		if !ok {
			continue
		}
		out.Tickets = append(out.Tickets, s.Tickets...)
		out.Agents = append(out.Agents, s.Agents...)
		if p := withReading(s.Plan, reading, now); p.Current > out.Plan.Current {
			out.Plan.Current = p.Current
		}
	}
	return out, nil
}

// latestSample is a run's newest resource sample; false before its first.
func (b *backend) latestSample(ctx context.Context, runID int64) (resources.Sample, bool, error) {
	e, err := b.st.LastSubjectEvent(ctx, runID, "run", resources.EventSampled)
	if errors.Is(err, store.ErrNotFound) {
		return resources.Sample{}, false, nil
	}
	if err != nil {
		return resources.Sample{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	var s resources.Sample
	if err := json.Unmarshal([]byte(e.Body), &s); err != nil {
		return resources.Sample{}, false, fmt.Errorf("read resource sample %d: %w", e.ID, err)
	}
	return s, true, nil
}

// StackPeak is the largest ticket stack this server measured for the repos
// of its running runs, 0 for none; a peak that cannot be read counts as
// none, leaving the default to plan by.
func (b *backend) StackPeak(ctx context.Context) int64 {
	runs, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return 0
	}
	var peak int64
	for _, r := range runs {
		if n, err := b.st.StackPeak(ctx, r.Repo); err == nil {
			peak = max(peak, n)
		}
	}
	return peak
}
