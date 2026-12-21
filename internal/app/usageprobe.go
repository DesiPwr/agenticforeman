package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventUsageProbed records one read of the plan's weekly usage outside a
// turn. Its subject is usageSubject and its body a claudecli.Probe.
const EventUsageProbed = "usage_probed"

const usageSubject = "plan"

// prober reads plan usage outside a turn. *claudecli.Runner is one.
type prober interface {
	ProbeUsage(ctx context.Context) (claudecli.Probe, error)
}

// usageProbe probes plan usage for the capacity checks and records each
// reading on the run, so the API can show the last one.
type usageProbe struct {
	runner prober
	st     *store.Store
	runID  int64
}

// ProbeUsage probes and records the reading, read or not. A failure to
// record it does not fail the probe, whose figure the runner already holds.
func (u usageProbe) ProbeUsage(ctx context.Context) error {
	p, err := u.runner.ProbeUsage(ctx)
	if body, jerr := json.Marshal(p); jerr == nil {
		_, _ = u.st.AppendEvent(context.WithoutCancel(ctx),
			store.Event{RunID: u.runID, Kind: EventUsageProbed, Subject: usageSubject, Body: string(body)})
	}
	if err != nil {
		return fmt.Errorf("probe plan usage: %w", err)
	}
	return nil
}

// lastUsageProbe is the run's last recorded probe; before its first, the
// error is store.ErrNotFound.
func lastUsageProbe(ctx context.Context, st *store.Store, runID int64) (*api.UsageProbe, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, usageSubject, EventUsageProbed)
	if err != nil {
		return nil, fmt.Errorf("read usage probes: %w", err)
	}
	if len(evs) == 0 {
		return nil, fmt.Errorf("run %d has probed no usage: %w", runID, store.ErrNotFound)
	}
	var p claudecli.Probe
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &p); err != nil {
		return nil, fmt.Errorf("read usage probe: %w", err)
	}
	return &api.UsageProbe{Known: p.Known, Weekly: p.Weekly, At: p.At, Reason: p.Reason}, nil
}
