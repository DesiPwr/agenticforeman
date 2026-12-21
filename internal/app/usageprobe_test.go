package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
)

type fakeProber struct {
	p   claudecli.Probe
	err error
}

func (f fakeProber) ProbeUsage(context.Context) (claudecli.Probe, error) { return f.p, f.err }

// Each probe is recorded on the run, so the API, and a UI over it, shows
// the last one with no change to the core.
func TestRunStatusShowsTheLastUsageProbe(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if s, err := f.b.RunStatus(ctx, api.Latest); err != nil || s.UsageProbe != nil {
		t.Fatalf("RunStatus = %+v, %v; want no probe before any was read", s.UsageProbe, err)
	}
	at := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	read := usageProbe{runner: fakeProber{p: claudecli.Probe{Known: true, Weekly: 0.69, At: at}}, st: f.st, runID: f.run.ID}
	if err := read.ProbeUsage(ctx); err != nil {
		t.Fatalf("ProbeUsage: %v", err)
	}
	s, err := f.b.RunStatus(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if want := (api.UsageProbe{Known: true, Weekly: 0.69, At: at}); s.UsageProbe == nil || !s.UsageProbe.At.Equal(at) ||
		s.UsageProbe.Known != want.Known || s.UsageProbe.Weekly != want.Weekly {
		t.Fatalf("UsageProbe = %+v, want %+v", s.UsageProbe, want)
	}

	// A probe that could not be read is shown as unknown, with why, and the
	// error still reaches the capacity checks.
	why := errors.New("plan usage text not understood")
	failed := usageProbe{runner: fakeProber{p: claudecli.Probe{At: at.Add(10 * time.Minute), Reason: why.Error()}, err: why},
		st: f.st, runID: f.run.ID}
	if err := failed.ProbeUsage(ctx); !errors.Is(err, why) {
		t.Fatalf("ProbeUsage: err = %v, want the probe's", err)
	}
	s, err = f.b.RunStatus(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if u := s.UsageProbe; u == nil || u.Known || u.Weekly != 0 || u.Reason != why.Error() {
		t.Errorf("UsageProbe after a failed probe = %+v, want unknown with why", u)
	}
	// Another run's probes are its own.
	if old, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID-1)); err != nil || old.UsageProbe != nil {
		t.Errorf("the old run's UsageProbe = %+v, %v; want none", old.UsageProbe, err)
	}
}
