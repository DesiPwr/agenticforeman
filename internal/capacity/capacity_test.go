package capacity

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const gib = 1 << 30

func limits() Limits {
	return Limits{
		MemoryFloor: 2 * gib, SandboxMemory: gib, LoadCap: 8, MaxSandbox: 4,
		UsageMax: 0.8, WeeklyCap: 0.95,
	}
}

func TestCheck(t *testing.T) {
	calm := Reading{FreeMemory: 8 * gib, Load: 2, Usage: 0.3, Weekly: 0.3}
	tests := []struct {
		name      string
		r         Reading
		live, new int
		check     string
		stop      bool
		why       string
	}{
		{name: "room for one more", r: calm, live: 1},
		{name: "memory falls under the floor after the sandbox", r: Reading{FreeMemory: 2*gib + gib/2, Load: 2},
			check: CheckMemory, why: "under the floor"},
		{name: "memory counts sandboxes started since the last reading", r: Reading{FreeMemory: 4 * gib, Load: 2},
			new: 2, check: CheckMemory},
		{name: "memory just at the floor passes", r: Reading{FreeMemory: 3 * gib, Load: 2}},
		{name: "load at the cap", r: Reading{FreeMemory: 8 * gib, Load: 8}, check: CheckLoad, why: "load average 8.00"},
		{name: "sandboxes at max_sandbox", r: calm, live: 4, check: CheckSandboxes, why: "4 live sandboxes"},
		{name: "usage at the threshold", r: Reading{FreeMemory: 8 * gib, Usage: 0.8, Weekly: 0.5}, check: CheckUsage, why: "80%"},
		{name: "weekly over the cap stops the run", r: Reading{FreeMemory: 8 * gib, Usage: 0.96, Weekly: 0.96},
			check: CheckWeekly, stop: true, why: "weekly"},
		{name: "unknown readings are skipped", r: Reading{FreeMemory: Unknown, Load: Unknown}, live: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := limits().Check(tt.r, tt.live, tt.new)
			if v.Check != tt.check || v.Stop != tt.stop {
				t.Fatalf("Check = %+v, want check %q stop %v", v, tt.check, tt.stop)
			}
			if v.OK() != (tt.check == "") {
				t.Errorf("OK() = %v with check %q", v.OK(), v.Check)
			}
			if !strings.Contains(v.Reason, tt.why) {
				t.Errorf("Reason = %q, want it to say %q", v.Reason, tt.why)
			}
			if tt.check != "" && v.Reason == "" {
				t.Error("a failed check must say why")
			}
		})
	}
}

func TestWithDefaults(t *testing.T) {
	l := Limits{}.WithDefaults(6)
	if l.MaxSandbox != DefaultMaxSandbox || l.LoadCap != 6 || l.MemoryFloor != DefaultMemoryFloor ||
		l.SandboxMemory != DefaultSandboxMemory || l.UsageMax != DefaultUsageMax || l.WeeklyCap != DefaultWeeklyCap {
		t.Errorf("WithDefaults = %+v", l)
	}
	set := Limits{MaxSandbox: 2, LoadCap: 3, MemoryFloor: 1, SandboxMemory: 1, UsageMax: 0.5, WeeklyCap: 0.9, DockerMargin: 1}
	if got := set.WithDefaults(6); got != set {
		t.Errorf("WithDefaults replaced set limits: %+v", got)
	}
}

type fakeMachine struct {
	m   Machine
	err error
}

func (f fakeMachine) Read(context.Context) (Machine, error) { return f.m, f.err }

type fakeUsage struct{ current, weekly float64 }

func (f fakeUsage) PlanUsage() (float64, float64) { return f.current, f.weekly }

func TestGate(t *testing.T) {
	tests := []struct {
		name    string
		machine fakeMachine
		usage   PlanUsage
		check   string
		why     string
	}{
		{name: "fine", machine: fakeMachine{m: Machine{FreeMemory: 8 * gib, Load: 1}}, usage: fakeUsage{0.1, 0.1}},
		{name: "plan usage reaches the check", machine: fakeMachine{m: Machine{FreeMemory: 8 * gib}},
			usage: fakeUsage{0.9, 0.5}, check: CheckUsage},
		{name: "weekly usage reaches the check", machine: fakeMachine{m: Machine{FreeMemory: 8 * gib}},
			usage: fakeUsage{0.97, 0.97}, check: CheckWeekly},
		{name: "no usage reader skips usage", machine: fakeMachine{m: Machine{FreeMemory: 8 * gib}}},
		{name: "an unsupported machine skips memory and load", machine: fakeMachine{err: errors.ErrUnsupported}},
		{name: "a failed reading waits and says why", machine: fakeMachine{err: errors.New("vm_stat: boom")},
			check: CheckMemory, why: "vm_stat: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Gate{Limits: limits(), Machine: tt.machine, Usage: tt.usage}
			v := g.Check(context.Background(), 0, 0)
			if v.Check != tt.check || !strings.Contains(v.Reason, tt.why) {
				t.Errorf("Check = %+v, want check %q saying %q", v, tt.check, tt.why)
			}
		})
	}
}

// A project's usage limits change while its run builds; the next check
// uses them, zero being the defaults.
func TestGateTakesNewUsageLimits(t *testing.T) {
	g := &Gate{Limits: limits(), Machine: fakeMachine{err: errors.ErrUnsupported}, Usage: fakeUsage{current: 0.5, weekly: 0.5}}
	if v := g.Check(context.Background(), 0, 0); !v.OK() {
		t.Fatalf("50%% at the default limits: %+v, want a pass", v)
	}
	g.SetUsageLimits(0.4, 0)
	if v := g.Check(context.Background(), 0, 0); v.Check != CheckUsage || v.Stop {
		t.Fatalf("50%% over a usage_max of 40%%: %+v, want a wait", v)
	}
	g.SetUsageLimits(0, 0.5)
	if v := g.Check(context.Background(), 0, 0); !v.Stop {
		t.Fatalf("weekly 50%% at a weekly cap of 50%%: %+v, want a stop", v)
	}
	g.SetUsageLimits(0, 0)
	if l := g.limits(); l.UsageMax != DefaultUsageMax || l.WeeklyCap != DefaultWeeklyCap {
		t.Fatalf("limits = %+v, want the defaults", l)
	}
}

// A project's max_sandbox changes while its run builds; the next check
// uses it.
func TestGateTakesANewSandboxCap(t *testing.T) {
	g := &Gate{Limits: limits(), Machine: fakeMachine{err: errors.ErrUnsupported}}
	if v := g.Check(context.Background(), 4, 0); v.Check != CheckSandboxes {
		t.Fatalf("4 live at max_sandbox 4: %+v, want a wait", v)
	}
	g.SetMaxSandbox(6)
	if v := g.Check(context.Background(), 4, 0); !v.OK() {
		t.Fatalf("4 live at max_sandbox 6: %+v, want a pass", v)
	}
	g.SetMaxSandbox(0)
	if v := g.Check(context.Background(), 4, 0); v.Check != CheckSandboxes {
		t.Fatalf("max_sandbox 0 is the default of %d: %+v, want a wait", DefaultMaxSandbox, v)
	}
}

// With cpu_idle_floor set, new tickets wait only while the CPU is busier
// than the floor allows, and the load cap is not checked; a CPU afm cannot
// read falls back to the load cap.
func TestCheckCPUIdleFloor(t *testing.T) {
	l := limits()
	l.CPUIdleFloor = 20
	tests := []struct {
		name  string
		r     Reading
		check string
		why   []string
	}{
		{name: "idle over the floor ignores a load over the cap", r: Reading{FreeMemory: 8 * gib, Load: 15.79, CPUIdle: 73}},
		{name: "idle under the floor waits", r: Reading{FreeMemory: 8 * gib, Load: 2, CPUIdle: 12.5}, check: CheckCPU,
			why: []string{"CPU idle 12% is under the floor of 20%", "load average 2.00", "8192 MiB available"}},
		{name: "idle unknown falls back to the load cap", r: Reading{FreeMemory: 8 * gib, Load: 9, CPUIdle: Unknown}, check: CheckLoad},
		{name: "a hold says how much of the CPU afm took itself, counted as idle", r: Reading{FreeMemory: 8 * gib, Load: 2, CPUIdle: 15, OwnCPU: 10},
			check: CheckCPU, why: []string{"CPU idle 15% is under the floor of 20%", "afm itself used 10%, counted as idle"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := l.Check(tt.r, 0, 0)
			if v.Check != tt.check {
				t.Fatalf("Check = %+v, want check %q", v, tt.check)
			}
			for _, w := range tt.why {
				if !strings.Contains(v.Reason, w) {
					t.Errorf("Reason = %q, want it to say %q", v.Reason, w)
				}
			}
		})
	}
}

// The load hold names the measured CPU idle and available memory beside the
// load average, so a person sees whether the machine is really busy.
func TestLoadHoldNamesCPUIdleAndMemory(t *testing.T) {
	v := limits().Check(Reading{FreeMemory: 20 * gib, Load: 15.79, CPUIdle: 73}, 0, 0)
	want := "load average 15.79 is at or over the cap of 8.00 (CPU 73% idle, 20480 MiB available)"
	if v.Check != CheckLoad || v.Reason != want {
		t.Fatalf("Check = %+v, want reason %q", v, want)
	}
	v = limits().Check(Reading{FreeMemory: Unknown, Load: 9, CPUIdle: Unknown}, 0, 0)
	if want := "load average 9.00 is at or over the cap of 8.00 (CPU idle unknown, available memory unknown)"; v.Reason != want {
		t.Fatalf("Reason = %q, want %q", v.Reason, want)
	}
}

// the gate's CPU hold says how much afm's own process took, as the
// machine read it.
func TestGateHoldSaysAfmsOwnCPU(t *testing.T) {
	g := &Gate{Limits: limits(), CPUs: 14, Machine: fakeMachine{m: Machine{FreeMemory: 8 * gib, Load: 2, CPUIdle: 12, OwnCPU: 40}}}
	g.SetMachineLimits(0, 0, 25)
	v := g.Check(context.Background(), 0, 0)
	if v.Check != CheckCPU || !strings.Contains(v.Reason, "afm itself used 40%, counted as idle") {
		t.Fatalf("Check = %+v, want a CPU hold naming afm's own 40%%", v)
	}
}

// A project's load cap, memory floor and CPU idle floor change while its
// run builds; the next check uses them, zero being the defaults.
func TestGateTakesNewMachineLimits(t *testing.T) {
	g := &Gate{Limits: limits(), CPUs: 14, Machine: fakeMachine{m: Machine{FreeMemory: 4 * gib, Load: 15.79, CPUIdle: 73}}}
	if v := g.Check(context.Background(), 0, 0); v.Check != CheckLoad {
		t.Fatalf("load 15.79 at a cap of 8: %+v, want a wait", v)
	}
	g.SetMachineLimits(16, 0, 0)
	if v := g.Check(context.Background(), 0, 0); !v.OK() {
		t.Fatalf("load 15.79 under a cap of 16: %+v, want a pass", v)
	}
	g.SetMachineLimits(16, 3500, 0)
	if v := g.Check(context.Background(), 0, 0); v.Check != CheckMemory {
		t.Fatalf("a 3500 MiB floor with 4 GiB free less a sandbox: %+v, want a wait", v)
	}
	g.SetMachineLimits(0, 0, 50)
	if v := g.Check(context.Background(), 0, 0); !v.OK() {
		t.Fatalf("73%% idle over a floor of 50%%, load ignored: %+v, want a pass", v)
	}
	g.SetMachineLimits(0, 0, 0)
	if l := g.limits(); l.LoadCap != 14 || l.MemoryFloor != DefaultMemoryFloor || l.CPUIdleFloor != 0 {
		t.Fatalf("limits = %+v, want the defaults: a load cap of 14 CPUs, the default floor, no CPU idle floor", l)
	}
}
