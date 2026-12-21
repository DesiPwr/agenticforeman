package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// The server reads and keeps the plan usage limit, refusing one
// not above 0 and at most 1.
func TestTheServerKeepsTheUsageLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	u, err := f.b.UsageLimit(ctx)
	if err != nil || u.Limit != 0.8 || u.Default != 0.8 {
		t.Fatalf("limit = %+v, %v; want the default 80%%", u, err)
	}
	if u, err := f.b.SetUsageLimit(ctx, 0.85, "ann"); err != nil || u.Limit != 0.85 {
		t.Fatalf("set = %+v, %v; want 0.85", u, err)
	}
	for _, bad := range []float64{0, 1.2} {
		if _, err := f.b.SetUsageLimit(ctx, bad, "ann"); !errors.Is(err, api.ErrInvalid) {
			t.Errorf("set %v: err = %v; want ErrInvalid", bad, err)
		}
	}
	if v, err := f.st.UsageLimit(ctx); err != nil || v != 0.85 {
		t.Errorf("kept %v, %v; want 0.85", v, err)
	}
}

// A running run's limit, as the tuner hands it over, holds its
// runner and capacity checks to it and is recorded as the run's, which the
// resources page and the inbox show.
func TestARunsLiveUsageLimitIsRecordedAsItsOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	runner, err := claudecli.New(claudecli.Config{TimeCap: time.Minute, UsageMax: 0.8})
	if err != nil {
		t.Fatal(err)
	}
	gate := &capacity.Gate{}
	live := liveParts{runner: runner, room: gate, st: f.st, run: f.run.ID}
	if err := live.SetUsageLimits(ctx, 0.65, 0); err != nil {
		t.Fatal(err)
	}
	r, err := f.st.GetRun(ctx, f.run.ID)
	if err != nil || r.UsageMax != 0.65 || r.WeeklyCap != capacity.DefaultWeeklyCap {
		t.Errorf("run's limits = %v, %v (%v); want 0.65 and the default weekly cap", r.UsageMax, r.WeeklyCap, err)
	}
	if gate.Limits.UsageMax != 0.65 {
		t.Errorf("capacity checks' usage limit = %v; want 0.65", gate.Limits.UsageMax)
	}
}

// Placement reads the setting at every placement, so a change
// holds from the next one on without a restart.
func TestPlacementReadsTheUsageLimitEachTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	pool := machinePool{st: f.st, repo: "o/r", server: unnamedServer}
	need, _, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"})
	if err != nil || need.UsageLimit != 0.8 {
		t.Fatalf("need = %+v, %v; want the 80%% default", need, err)
	}
	if _, err := f.b.SetUsageLimit(ctx, 0.6, "ann"); err != nil {
		t.Fatal(err)
	}
	if need, _, err := pool.Candidates(ctx, tracker.Ticket{Key: "DEV-1"}); err != nil || need.UsageLimit != 0.6 {
		t.Errorf("need = %+v, %v after setting 60%%; want it read", need, err)
	}
}
