package app

import (
	"context"
	"log/slog"
	"runtime"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A Mac with a high load average and a half idle CPU, or a low load and a
// busy CPU: a run with no floor or load cap of its own checks CPU idle on
// macOS and the load cap on Linux, and one that sets either keeps it.
func TestCapacityGateDefaultIdleFloor(t *testing.T) {
	mac := runtime.GOOS == "darwin"
	byPlatform := func(darwin, other string) string {
		if mac {
			return darwin
		}
		return other
	}
	loaded := capacity.Machine{FreeMemory: 32 << 30, Load: 20, CPUIdle: 50}
	busy := capacity.Machine{FreeMemory: 32 << 30, Load: 1, CPUIdle: 10}
	tests := []struct {
		name string
		o    cli.RunOptions
		m    capacity.Machine
		want string
	}{
		{"unset, load over the CPU count", cli.RunOptions{}, loaded, byPlatform("", capacity.CheckLoad)},
		{"unset, CPU under 25% idle", cli.RunOptions{}, busy, byPlatform(capacity.CheckCPU, "")},
		{"load cap set", cli.RunOptions{LoadCap: 30}, busy, ""},
		{"load cap set and reached", cli.RunOptions{LoadCap: 16}, loaded, capacity.CheckLoad},
		{"floor set", cli.RunOptions{CPUIdleFloor: 60}, loaded, capacity.CheckCPU},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := capacityGate(tt.o, nil, nil, nil, 8)
			g.Machine = fixedMachine{tt.m}
			if v := g.Check(context.Background(), 0, 0); v.Check != tt.want {
				t.Fatalf("check = %q (%s), want %q", v.Check, v.Reason, tt.want)
			}
		})
	}
}

// The live tuner sets the gate's floor again at each tick, so it must hold
// to the same default as the gate started with, and take a floor turned off
// while the run builds.
func TestProjectTunerHoldsTheDefaultIdleFloor(t *testing.T) {
	t.Parallel()
	byDefault := 0.0
	if runtime.GOOS == "darwin" {
		byDefault = 25
	}
	tests := []struct {
		name string
		o    api.RunOptions
		want float64
	}{
		{"neither floor nor load cap", api.RunOptions{GitHubRepo: "o/r", Repo: "/r"}, byDefault},
		{"floor turned off", api.RunOptions{GitHubRepo: "o/r", Repo: "/r", CPUIdleFloorOff: true}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tick, turnOff := tunedFloor(t, tt.o)
			if got := tick(); got != tt.want {
				t.Fatalf("floor after a tick = %v, want %v", got, tt.want)
			}
			turnOff()
			if got := tick(); got != 0 {
				t.Fatalf("floor after it was turned off = %v, want 0", got)
			}
		})
	}
}

// tunedFloor starts a run of a project kept with o and its live tuner. tick
// runs the tuner once and gives the floor it set on the gate, -1 when it set
// none; turnOff turns the project's floor off.
func tunedFloor(t *testing.T, o api.RunOptions) (tick func() float64, turnOff func()) {
	t.Helper()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "afm", Options: o})); err != nil {
		t.Fatal(err)
	}
	p, err := f.b.Project(ctx, "afm")
	if err != nil {
		t.Fatal(err)
	}
	started := cli.RunOptions{ProjectName: "afm"}.WithProject(p, map[string]bool{"ProjectName": true})
	live := &fakeLive{}
	tune, err := projectTuner(ctx, f.st, started, pack.Default(), live, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	tick = func() float64 {
		live.cpuIdleFloor = -1
		if _, err := tune(ctx); err != nil {
			t.Fatal(err)
		}
		return live.cpuIdleFloor
	}
	turnOff = func() {
		s := p.Options.Settings()
		s.CPUIdleFloorOff = true
		if _, err := f.b.SetProjectSettings(ctx, "afm", s, "ann", p.Version); err != nil {
			t.Fatal(err)
		}
	}
	return tick, turnOff
}

// The Setup screen's capacity says the floor in force, and whether it is
// the default, for the machine and for each project.
func TestCapacitySaysTheIdleFloorInForce(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for name, options := range map[string]string{"plain": `{"GitHubRepo":"o/p"}`, "set": `{"GitHubRepo":"o/s","CPUIdleFloor":10}`} {
		if _, err := f.st.CreateProject(ctx, store.Project{Name: name, Options: options}); err != nil {
			t.Fatal(err)
		}
	}
	f.b.cfg.Machine = fakeMachine{capacity.Machine{FreeMemory: 8 << 30, Load: 1, CPUIdle: 80}}
	got, err := f.b.Capacity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	floor, _ := capacity.IdleFloor(runtime.GOOS, 0, false, 0)
	if m := got.Machine; m.CPUIdle != 80 || m.CPUIdleFloor != floor || !m.CPUIdleFloorDefault {
		t.Errorf("machine = %+v; want CPU 80%% idle and the default floor %v", m, floor)
	}
	for _, p := range got.Projects {
		want, byDefault := floor, true
		if p.Name == "set" {
			want, byDefault = 10, false
		}
		if p.CPUIdleFloor != want || p.CPUIdleFloorDefault != byDefault {
			t.Errorf("project %s floor = %v (default %v), want %v (default %v)", p.Name, p.CPUIdleFloor, p.CPUIdleFloorDefault, want, byDefault)
		}
	}
}
