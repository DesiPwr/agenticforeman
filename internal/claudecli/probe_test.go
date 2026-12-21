package claudecli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseWeekly(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want float64
		bad  bool
	}{
		{name: "the captured output", in: capturedUsage, want: 0.69},
		{name: "a fraction of a percent", in: "Current week (all models): 12.5% used\n", want: 0.125},
		{name: "none used", in: "Current week (all models): 0% used", want: 0},
		{name: "all used", in: "  Current week (all models): 100% used · resets soon", want: 1},
		{name: "a per-model week is not the figure", in: "Current week (Opus): 40% used\n", bad: true},
		{name: "another format", in: "Weekly limit: about two thirds gone\n", bad: true},
		{name: "no output", in: "", bad: true},
		{name: "over 100%", in: "Current week (all models): 140% used", bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseWeekly(tt.in)
			if tt.bad {
				if !errors.Is(err, ErrUsageUnreadable) {
					t.Errorf("ParseWeekly = %v, %v; want ErrUsageUnreadable", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("ParseWeekly = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// probeRunner is a test runner whose fake CLI answers /usage as scenario says.
func probeRunner(t *testing.T, scenario string) (*Runner, string) {
	t.Helper()
	r, rec := testRunner(t, 10*time.Second)
	setUsageScenario(r, scenario)
	return r, rec
}

func setUsageScenario(r *Runner, scenario string) {
	r.cfg.Env = append(slices.DeleteFunc(slices.Clone(r.cfg.Env), func(e string) bool {
		return strings.HasPrefix(e, "FAKE_USAGE=")
	}), "FAKE_USAGE="+scenario)
}

func TestProbeReadsTheWeeklyFigureWithNoTurn(t *testing.T) {
	r, rec := probeRunner(t, "captured")
	before := time.Now()
	p, err := r.ProbeUsage(context.Background())
	if err != nil {
		t.Fatalf("ProbeUsage: %v", err)
	}
	if !p.Known || p.Weekly != 0.69 || p.At.Before(before) || p.Reason != "" {
		t.Errorf("Probe = %+v, want 69%% known now", p)
	}
	if got := r.UsageProbe(); got != p {
		t.Errorf("UsageProbe = %+v, want the last probe %+v", got, p)
	}
	fr := readRecord(t, rec, "usage")
	if !slices.Equal(fr.Args, []string{"-p", "/usage"}) {
		t.Errorf("args = %q, want -p /usage only", fr.Args)
	}
	for _, e := range fr.Env {
		if strings.HasPrefix(e, "LINEAR_API_KEY=") || strings.HasPrefix(e, "GH_TOKEN=") {
			t.Errorf("the probe was given afm's key %q", e)
		}
	}
}

// The probe's figure is read through PlanUsage, as the turns' reports are,
// and the higher of the two counts.
func TestPlanUsageTakesTheHigherOfProbeAndTurns(t *testing.T) {
	r, _ := probeRunner(t, "captured")
	if _, err := r.ProbeUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cur, week := r.PlanUsage(); cur != 0.69 || week != 0.69 {
		t.Errorf("PlanUsage after the probe = %v, %v; want 0.69, 0.69", cur, week)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok low"}); err != nil {
		t.Fatal(err)
	}
	if cur, week := r.PlanUsage(); cur != 0.69 || week != 0.69 {
		t.Errorf("PlanUsage with a turn at 37%% = %v, %v; want the probe's 0.69", cur, week)
	}
	if _, err := r.Resume(context.Background(), Request{Dir: t.TempDir(), SessionID: "s", Prompt: "usage90 high"}); err != nil {
		t.Fatal(err)
	}
	if cur, week := r.PlanUsage(); cur != 0.9 || week != 0.9 {
		t.Errorf("PlanUsage with a turn at 90%% = %v, %v; want the turn's 0.9", cur, week)
	}
}

// Text the probe cannot read is unknown: it neither counts as 0% over a
// higher figure nor as 100%.
func TestUnreadableProbeIsUnknown(t *testing.T) {
	r, _ := probeRunner(t, "captured")
	if _, err := r.ProbeUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	setUsageScenario(r, "garbage")
	p, err := r.ProbeUsage(context.Background())
	if !errors.Is(err, ErrUsageUnreadable) {
		t.Fatalf("ProbeUsage of unknown text: err = %v, want ErrUsageUnreadable", err)
	}
	if p.Known || p.Weekly != 0 || !strings.Contains(p.Reason, "Weekly limit: about two thirds gone") {
		t.Errorf("Probe = %+v, want unknown, saying what it could not read", p)
	}
	if got := r.UsageProbe(); got != p {
		t.Errorf("UsageProbe = %+v, want the failed probe %+v", got, p)
	}
	if cur, week := r.PlanUsage(); cur != 0 || week != 0 {
		t.Errorf("PlanUsage with the probe unknown and no turns = %v, %v; want 0, 0", cur, week)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok low"}); err != nil {
		t.Fatal(err)
	}
	if cur, week := r.PlanUsage(); cur != 0.37 || week != 0.37 {
		t.Errorf("PlanUsage with the probe unknown = %v, %v; want the turn's 0.37", cur, week)
	}
}

func TestProbeOfAFailingCLIIsUnknown(t *testing.T) {
	r, _ := probeRunner(t, "crash")
	p, err := r.ProbeUsage(context.Background())
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("ProbeUsage: err = %v, want the CLI's stderr", err)
	}
	if p.Known || p.Reason == "" {
		t.Errorf("Probe = %+v, want unknown with a reason", p)
	}
}

// A probe over the threshold stops new agents, as a turn's report would.
func TestProbeOverTheThresholdStartsNothingNew(t *testing.T) {
	r, _ := probeRunner(t, "captured")
	r.cfg.UsageMax = 0.6
	if _, err := r.ProbeUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok x"}); !errors.Is(err, ErrUsageCap) {
		t.Errorf("Start at 69%% over 60%%: err = %v, want ErrUsageCap", err)
	}
}

// A project's usage_max changes while its run builds; the next agent is
// held to it.
func TestANewUsageMaxAppliesToTheNextAgent(t *testing.T) {
	r, _ := probeRunner(t, "captured")
	if _, err := r.ProbeUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []float64{0, 1.2} {
		if err := r.SetUsageMax(bad); err == nil {
			t.Fatalf("SetUsageMax(%v): want a refusal", bad)
		}
	}
	if err := r.SetUsageMax(0.6); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), Request{Dir: t.TempDir(), Prompt: "ok x"}); !errors.Is(err, ErrUsageCap) {
		t.Errorf("Start at 69%% over a new 60%%: err = %v, want ErrUsageCap", err)
	}
}

func TestParseReset(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no time zone data: %v", err)
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		in   string
		now  time.Time
		want time.Time
	}{
		{name: "the captured output", in: capturedUsage, now: now, want: time.Date(2026, 11, 29, 8, 0, 0, 0, ny)},
		{name: "minutes and pm", in: "Current week (all models): 5% used · resets Dec 3 at 4:30pm (UTC)", now: now,
			want: time.Date(2026, 12, 3, 16, 30, 0, 0, time.UTC)},
		{name: "a reset in the new year", in: "Current week (all models): 5% used · resets Jan 2 at 12am (UTC)",
			now: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), want: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)},
		{name: "a reset just past", in: "Current week (all models): 77% used · resets Nov 29 at 8am (UTC)",
			now: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), want: time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)},
		{name: "no time zone is the server's", in: "Current week (all models): 5% used · resets Dec 3 at 9am", now: now,
			want: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)},
		{name: "no reset", in: "Current week (all models): 12.5% used\n", now: now},
		{name: "a reset afm cannot read", in: "Current week (all models): 100% used · resets soon", now: now},
		{name: "an unknown time zone", in: "Current week (all models): 5% used · resets Dec 3 at 9am (Mars/Olympus)", now: now},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseReset(tt.in, tt.now); !got.Equal(tt.want) {
				t.Errorf("ParseReset = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestProbeReadsTheWeeksReset(t *testing.T) {
	r, _ := probeRunner(t, "captured")
	p, err := r.ProbeUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.ResetsAt.IsZero() || p.ResetsAt.Month() != time.November || p.ResetsAt.Day() != 29 {
		t.Errorf("Probe.ResetsAt = %v, want Nov 29", p.ResetsAt)
	}
}
