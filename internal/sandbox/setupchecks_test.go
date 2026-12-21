package sandbox

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// A stack's setup checks run in it as it comes up, before afm records it
// healthy, so no stack_test, run_check or gate check can reach it first;
// a stack brought up again runs them again.
func TestAStackRunsItsSetupChecksBeforeItIsHealthy(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkOut: "ok"}
	rec := &recorder{}
	f := newFixture(t)
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm17", Docker: d,
		Stack:  &Stack{Runner: &Runner{Image: "golang:1.25"}, SetupChecks: []string{"afm-dp-setup"}, CheckTimeout: time.Minute},
		Record: rec.record})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(m.Close)
	for range 2 {
		if _, err := m.Create(context.Background(), "DEV-1", "first"); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	if got, want := stackOrder(t, rec), []string{"setup", HealthHealthy, "setup", HealthHealthy}; !slices.Equal(got, want) {
		t.Fatalf("stack events = %q, want %q", got, want)
	}
}

// stackOrder is what rec holds about the stack, in order: each stack
// event's health, and "setup" for each run of the setup check, which it
// checks was afm's passing run of afm-dp-setup.
func stackOrder(t *testing.T, rec *recorder) []string {
	t.Helper()
	var order []string
	for _, e := range rec.events {
		var st StackStatus
		var rc CheckRun
		switch e.kind {
		case EventStack:
			if err := json.Unmarshal([]byte(e.body), &st); err != nil {
				t.Fatal(err)
			}
			order = append(order, st.Health)
		case EventStackCheck:
			if err := json.Unmarshal([]byte(e.body), &rc); err != nil {
				t.Fatal(err)
			}
			if rc.Name != "in-stack: afm-dp-setup" || rc.Command != "afm-dp-setup" || rc.By != "afm" || !rc.Passed {
				t.Errorf("setup run = %+v, want afm's passing run of afm-dp-setup", rc)
			}
			order = append(order, "setup")
		}
	}
	return order
}

// The ticket's stack, as its events name it: the same while it stays up or
// is only stopped, a new name once it is removed or failed and comes up
// again, or comes up as another project, as on another machine.
func TestCurrentStackNamesEachStackApart(t *testing.T) {
	at := time.Date(2026, 12, 15, 23, 50, 22, 0, time.UTC)
	ev := func(id int64, project, health string) StackEvent {
		return StackEvent{ID: id, At: at.Add(time.Duration(id) * time.Second), Status: StackStatus{Project: project, Health: health}}
	}
	up := ev(1, "afm35-xy-4817", HealthHealthy)
	for _, tt := range []struct {
		name string
		evs  []StackEvent
		want string
	}{
		{"none", nil, ""},
		{"up", []StackEvent{up}, "afm35-xy-4817, up at 2026-12-15T23:50:23Z (event 1)"},
		{"stopped and started", []StackEvent{up, ev(2, "afm35-xy-4817", HealthStopped), ev(3, "afm35-xy-4817", HealthHealthy)},
			"afm35-xy-4817, up at 2026-12-15T23:50:23Z (event 1)"},
		{"removed", []StackEvent{up, ev(2, "afm35-xy-4817", HealthRemoved)}, ""},
		{"removed and up again", []StackEvent{up, ev(2, "afm35-xy-4817", HealthRemoved), ev(3, "afm35-xy-4817", HealthHealthy)},
			"afm35-xy-4817, up at 2026-12-15T23:50:25Z (event 3)"},
		{"failed and up again", []StackEvent{up, ev(2, "afm35-xy-4817", HealthFailed), ev(3, "afm35-xy-4817", HealthHealthy)},
			"afm35-xy-4817, up at 2026-12-15T23:50:25Z (event 3)"},
		{"another project", []StackEvent{up, ev(2, "wl1-xy-4817", HealthHealthy)}, "wl1-xy-4817, up at 2026-12-15T23:50:24Z (event 2)"},
	} {
		if got := CurrentStack(tt.evs); got != tt.want {
			t.Errorf("%s: CurrentStack = %q, want %q", tt.name, got, tt.want)
		}
	}
}
