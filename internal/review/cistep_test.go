package review

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const qaCITiming = "Tested.\n\n```afm-qa\n" + `{"findings": [], "ci_step": [{"criterion": "internal/app tests run in under 4 minutes in CI", "check": "test", "max_seconds": 240}]}` + "\n```"

// A criterion only CI can show holds does not fail QA before the pull
// request exists: QA lists it for the CI step, and the gate passes.
func TestQADefersCIOnlyCriteriaToTheCIStep(t *testing.T) {
	var recorded []Recorded
	agents := &fakeAgents{t: t, qas: []string{qaCITiming}, reviews: []string{clean}}
	g, err := New(agents, Config{Checks: passing(), MaxRounds: 2, CheckTimeout: 10 * time.Second,
		Record: func(_ context.Context, _, kind, body string) {
			var r Recorded
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				t.Fatal(err)
			}
			if kind == EventQAFindings {
				recorded = append(recorded, r)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(context.Background(), in(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := CIStep{Criterion: "internal/app tests run in under 4 minutes in CI", Check: "test", MaxSeconds: 240}
	if !out.Passed || out.Rounds != 0 || len(agents.resumes) != 0 {
		t.Fatalf("outcome %+v after %d fix rounds, want a pass with none", out, len(agents.resumes))
	}
	if len(out.CIStep) != 1 || out.CIStep[0] != want {
		t.Errorf("CIStep = %+v, want %+v", out.CIStep, want)
	}
	if len(recorded) != 1 || len(recorded[0].CIStep) != 1 || recorded[0].CIStep[0] != want {
		t.Errorf("recorded QA rounds = %+v, want the CI-step criterion in the round", recorded)
	}
	if r := out.Report(); !strings.Contains(r, "Checked at the CI step") || !strings.Contains(r, want.Criterion) {
		t.Errorf("report does not say the criterion is checked at the CI step:\n%s", r)
	}
	if !strings.Contains(agents.qaStarts[0].Brief, "ci_step") {
		t.Errorf("QA brief does not say how to defer a criterion to the CI step:\n%s", agents.qaStarts[0].Brief)
	}
}

func TestParseQACIStep(t *testing.T) {
	tests := []struct {
		name  string
		block string
		want  []CIStep
		err   bool
	}{
		{"none", `{"findings": []}`, nil, false},
		{"check only", `{"findings": [], "ci_step": [{"criterion": "CI passes", "check": "lint"}]}`,
			[]CIStep{{Criterion: "CI passes", Check: "lint"}}, false},
		{"ci_step not a list", `{"findings": [], "ci_step": "test"}`, nil, true},
		{"max_seconds not a number", `{"findings": [], "ci_step": [{"criterion": "fast", "check": "test", "max_seconds": "240"}]}`, nil, true},
		{"no criterion", `{"findings": [], "ci_step": [{"check": "test"}]}`, nil, true},
		{"negative time", `{"findings": [], "ci_step": [{"criterion": "fast", "max_seconds": -1}]}`, nil, true},
		{"time without a check", `{"findings": [], "ci_step": [{"criterion": "fast", "max_seconds": 60}]}`, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseQA(qaBlock(tt.block))
			if errors.Is(err, ErrNoQA) != tt.err {
				t.Fatalf("err = %v, want an ErrNoQA %v", err, tt.err)
			}
			if !slices.Equal(got.CIStep, tt.want) {
				t.Errorf("CIStep = %+v, want %+v", got.CIStep, tt.want)
			}
		})
	}
}
