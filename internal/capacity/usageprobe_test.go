package capacity

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// probedUsage is a plan whose weekly figure only the probe knows, as before
// a run's first turn.
type probedUsage struct {
	calls  int
	weekly float64 // what the next probe reads
	seen   float64 // what PlanUsage reports: the last probe's figure
	err    error
}

func (p *probedUsage) ProbeUsage(context.Context) error {
	p.calls++
	if p.err != nil {
		return p.err
	}
	p.seen = p.weekly
	return nil
}

func (p *probedUsage) PlanUsage() (float64, float64) { return p.seen, p.seen }

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func probedGate(p *probedUsage, log *slog.Logger) (*Gate, *clock) {
	c := &clock{t: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	g := &Gate{Limits: limits(), Machine: fakeMachine{err: errors.ErrUnsupported}, Usage: p, Probe: p, Log: log, now: c.now}
	return g, c
}

// The probe runs before the first check reads usage, so a run whose plan
// is already over its weekly cap starts nothing.
func TestGateProbesBeforeTheFirstCheck(t *testing.T) {
	p := &probedUsage{weekly: 0.97}
	g, _ := probedGate(p, nil)
	if v := g.Check(context.Background(), 0, 0); v.Check != CheckWeekly || !v.Stop {
		t.Fatalf("first Check = %+v, want the weekly stop from the probe", v)
	}
	if p.calls != 1 {
		t.Errorf("probes = %d, want 1", p.calls)
	}
}

func TestGateProbesAgainEveryTenMinutes(t *testing.T) {
	p := &probedUsage{weekly: 0.5}
	g, c := probedGate(p, nil)
	steps := []struct {
		after time.Duration
		calls int
	}{
		{0, 1},
		{time.Minute, 1},
		{8*time.Minute + 59*time.Second, 1},
		{time.Second, 2}, // ten minutes after the first
		{5 * time.Minute, 2},
		{5 * time.Minute, 3},
	}
	for i, s := range steps {
		c.t = c.t.Add(s.after)
		g.Check(context.Background(), 0, 0)
		if p.calls != s.calls {
			t.Fatalf("step %d: probes = %d, want %d", i, p.calls, s.calls)
		}
	}
	// A failed probe waits its ten minutes too, rather than running at
	// every check.
	p.err = errors.New("unreadable")
	c.t = c.t.Add(DefaultProbeEvery)
	g.Check(context.Background(), 0, 0)
	g.Check(context.Background(), 0, 0)
	if p.calls != 4 {
		t.Errorf("probes after a failure = %d, want 4", p.calls)
	}
}

// A probe that cannot be read is said once, not every ten minutes; usage
// is then what turns reported, and the check goes on.
func TestGateLogsAFailingProbeOnce(t *testing.T) {
	var logs bytes.Buffer
	p := &probedUsage{err: errors.New(`claude -p /usage printed "Weekly limit: gone": plan usage text not understood`)}
	g, c := probedGate(p, slog.New(slog.NewTextHandler(&logs, nil)))
	for range 3 {
		if v := g.Check(context.Background(), 0, 0); !v.OK() {
			t.Fatalf("Check with the probe unknown = %+v, want a pass on the turns' 0%%", v)
		}
		c.t = c.t.Add(DefaultProbeEvery)
	}
	if n := strings.Count(logs.String(), "plan usage probe failed"); n != 1 {
		t.Fatalf("logged %d times, want once:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "Weekly limit: gone") {
		t.Errorf("the log does not say what could not be read:\n%s", logs.String())
	}
	// Once a probe reads again, a later failure is news and is said again.
	p.err = nil
	g.Check(context.Background(), 0, 0)
	c.t = c.t.Add(DefaultProbeEvery)
	p.err = errors.New("boom")
	g.Check(context.Background(), 0, 0)
	if n := strings.Count(logs.String(), "plan usage probe failed"); n != 2 {
		t.Errorf("logged %d times after a recovery and a new failure, want 2:\n%s", n, logs.String())
	}
}

func TestGateWithoutAProbeDoesNotProbe(t *testing.T) {
	g := &Gate{Limits: limits(), Machine: fakeMachine{err: errors.ErrUnsupported}, Usage: fakeUsage{0.1, 0.1}}
	if v := g.Check(context.Background(), 0, 0); !v.OK() {
		t.Errorf("Check = %+v, want a pass", v)
	}
}
