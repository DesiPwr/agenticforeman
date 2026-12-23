package app

import (
	"log/slog"
	"runtime"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// capacityGate checks the machine and the plan before each new builder,
// with the run's limits; probe reads plan usage before the first builder
// and every ten minutes after, cpus sets the default load cap, and the
// platform the default CPU idle floor.
func capacityGate(o cli.RunOptions, usage capacity.PlanUsage, probe capacity.UsageProbe, log *slog.Logger, cpus int) *capacity.Gate {
	floor, _ := capacity.IdleFloor(runtime.GOOS, o.CPUIdleFloor, o.CPUIdleFloorOff, o.LoadCap)
	l := capacity.Limits{
		MemoryFloor:   int64(o.MemoryFloorMB) << 20,
		SandboxMemory: int64(o.SandboxMemoryMB) << 20,
		LoadCap:       o.LoadCap,
		CPUIdleFloor:  floor,
		MaxSandbox:    o.MaxSandbox,
		UsageMax:      o.UsageMax,
		WeeklyCap:     o.WeeklyCap,
	}
	return &capacity.Gate{Limits: l.WithDefaults(cpus), Machine: capacity.System{CPU: &capacity.CPUMeter{}}, Usage: usage, Probe: probe,
		Log: log, CPUs: cpus}
}
