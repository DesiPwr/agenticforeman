package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

type usageNow struct{}

func (usageNow) PlanUsage() (float64, float64) { return 0, 0 }

type probeNone struct{}

func (probeNone) ProbeUsage(context.Context) error { return nil }

func TestCapacityGateTakesTheRunsLimits(t *testing.T) {
	t.Parallel()
	o := cli.RunOptions{UsageMax: 0.7, WeeklyCap: 0.9, MaxSandbox: 2, MemoryFloorMB: 512, SandboxMemoryMB: 300, LoadCap: 3, CPUIdleFloor: 20}
	g := capacityGate(o, usageNow{}, probeNone{}, nil, 8)
	want := capacity.Limits{UsageMax: 0.7, WeeklyCap: 0.9, MaxSandbox: 2, MemoryFloor: 512 << 20, SandboxMemory: 300 << 20, LoadCap: 3,
		CPUIdleFloor: 20, DockerMargin: capacity.DefaultDockerMargin}
	if g.Limits != want {
		t.Errorf("Limits = %+v, want %+v", g.Limits, want)
	}
	if g.Usage == nil || g.Machine == nil || g.Probe == nil {
		t.Error("the gate must read plan usage, probe it and read the machine")
	}
	if sys, ok := g.Machine.(capacity.System); !ok || sys.CPU == nil || g.CPUs != 8 {
		t.Errorf("Machine = %#v, CPUs %d; want the system read with its CPU measured, and 8 CPUs for the load cap's default", g.Machine, g.CPUs)
	}
	// Zero takes the defaults, with the load cap at the number of CPUs.
	d := capacityGate(cli.RunOptions{}, usageNow{}, probeNone{}, nil, 8).Limits
	if d.MaxSandbox != capacity.DefaultMaxSandbox || d.LoadCap != 8 || d.WeeklyCap != capacity.DefaultWeeklyCap {
		t.Errorf("defaults = %+v", d)
	}
}
