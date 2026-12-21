package resources

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func used(f float64) *float64 { return &f }

// Each sample lists every plan window the CLI reported, with the model it
// covers. A window whose reset has passed has no figure: what it stands at
// since is unknown, and 0% would be a guess.
func TestSampleListsEveryPlanWindow(t *testing.T) {
	later, earlier := at.Add(3*time.Hour), at.Add(-time.Minute)
	for _, tt := range []struct {
		name     string
		reported []ReportedWindow
		want     []PlanWindow // nil: no plan section at all
		// A UI reads a missing plan as no figure yet, and a null used as no
		// figure for that window.
		wantJSON string
	}{
		{"two windows", []ReportedWindow{
			{Name: "seven_day", Used: 0.69, ResetsAt: later},
			{Name: "seven_day_fable", Used: 0.4, ResetsAt: later},
		}, []PlanWindow{
			{Name: "seven_day", Model: ModelAll, Used: used(0.69), ResetsAt: later},
			{Name: "seven_day_fable", Model: "Fable", Used: used(0.4), ResetsAt: later},
		}, `"model":"Fable","used":0.4`},
		{"none", nil, nil, ""},
		{"reset since it was reported", []ReportedWindow{{Name: "five_hour", Used: 0.9, ResetsAt: earlier}},
			[]PlanWindow{{Name: "five_hour", Model: ModelAll, ResetsAt: earlier}}, `"used":null`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, body := samplePlan(t, tt.reported)
			var back Sample
			if err := json.Unmarshal([]byte(body), &back); err != nil {
				t.Fatal(err)
			}
			if !hasWindows(got, tt.want) || !hasWindows(back.Plan, tt.want) {
				t.Errorf("plan = %+v, recorded %+v, want windows %+v", got, back.Plan, tt.want)
			}
			if !strings.Contains(body, tt.wantJSON) || (tt.want == nil) == strings.Contains(body, `"plan"`) {
				t.Errorf("sample JSON %s, want it to contain %q, and a plan only with windows", body, tt.wantJSON)
			}
		})
	}
}

// samplePlan takes one sample with reported as the CLI's windows, and
// returns its plan and the JSON it was recorded as.
func samplePlan(t *testing.T, reported []ReportedWindow) (*PlanUsage, string) {
	t.Helper()
	ev := &fakeEvents{}
	s := newTestSampler(t, Config{Procs: fakeProcs{}, Events: ev, Windows: func() []ReportedWindow { return reported }})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got.Plan, ev.bodies[0]
}

// hasWindows is whether p lists want; a nil want is no plan at all.
func hasWindows(p *PlanUsage, want []PlanWindow) bool {
	if p == nil || want == nil {
		return (p == nil) == (want == nil)
	}
	return sameWindows(p.Windows, want)
}

func sameWindows(a, b []PlanWindow) bool {
	if a == nil || len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Name != y.Name || x.Model != y.Model || !x.ResetsAt.Equal(y.ResetsAt) || (x.Used == nil) != (y.Used == nil) ||
			x.Used != nil && *x.Used != *y.Used {
			return false
		}
	}
	return true
}

func TestModelOfAWindow(t *testing.T) {
	for name, want := range map[string]string{
		"seven_day": ModelAll, "five_hour": ModelAll, "seven_day_fable": "Fable", "seven_day_opus": "Opus",
		"five_hour_claude_code": "Claude Code", "overage": ModelAll,
	} {
		if got := modelOf(name); got != want {
			t.Errorf("modelOf(%q) = %q, want %q", name, got, want)
		}
	}
}
