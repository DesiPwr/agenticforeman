package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// A run's verdict that CI passed says nothing about a check that failed
// since on the same head, unless the run ignores it.
func TestTheSweepMarksADraftReadyOnlyWithNoCountedCheckFailed(t *testing.T) {
	t.Parallel()
	const verdict = `{"pr":8,"head":"sha8b","ignore":["Preview / deploy"],` +
		`"results":[{"name":"test","result":"passed"},{"name":"lint","result":"failed","ignored":true}]}`
	tests := []struct {
		name  string
		names []string
		fail  []string
		ready bool
	}{
		{"a check the rules do not require failed", []string{"test", "shard"}, []string{"shard"}, false},
		{"every check passed", []string{"test", "shard"}, nil, true},
		{"only a check the verdict marked ignored failed", []string{"test", "lint"}, []string{"lint"}, true},
		{"an ignored check that reported after the verdict failed", []string{"test", "deploy"}, []string{"deploy"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := retriedDraft(t)
			h.event(t, scheduler.EventCIPassed, "DEV-28", verdict)
			h.setChecks("sha8b", github.Checks{Total: len(tt.names), Names: tt.names, Failing: tt.fail})
			h.poll(t)
			if readied, _ := h.prs.marks(); slices.Equal(readied, []int{8}) != tt.ready {
				t.Fatalf("marked ready %v, want ready = %t", readied, tt.ready)
			}
		})
	}
}

// The event of marking a pull request ready names the checks that counted,
// and no ignored one.
func TestTheMarkedReadyEventNamesTheChecksCounted(t *testing.T) {
	t.Parallel()
	h := retriedDraft(t)
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8b","ignore":["lint"]}`)
	h.setChecks("sha8b", github.Checks{Total: 3, Names: []string{"unit", "build", "lint"}, Failing: []string{"lint"}})
	h.poll(t)
	evs, err := h.st.ListSubjectEvents(context.Background(), h.run.ID, "DEV-28", EventMarkedReady)
	if err != nil || len(evs) != 1 {
		t.Fatalf("events = %+v, %v; want one", evs, err)
	}
	if want := "CI passed on sha8b (checks counted: build, unit)"; !strings.Contains(evs[0].Body, want) {
		t.Errorf("event = %q, want it to hold %q", evs[0].Body, want)
	}
}
