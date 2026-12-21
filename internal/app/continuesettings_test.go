package app

import (
	"context"
	"log/slog"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// A run started with cpu_idle_floor 0, its project then set to 10 while it
// ran, and the server restarted: the continued run checks CPU idle, not
// the load average. Otherwise it held every ticket on a high load
// average with the CPU mostly idle, as it took its limits from its
// start and its tuner saw no change to apply.
func TestContinueRunTakesTheProjectsCurrentCapacity(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "dp", Options: api.RunOptions{GitHubRepo: "acme/dp", Repo: "/r",
		LoadCap: 16}})); err != nil {
		t.Fatal(err)
	}
	p, err := f.b.Project(ctx, "dp")
	if err != nil {
		t.Fatal(err)
	}
	started := cli.RunOptions{ProjectName: "dp"}.WithProject(p, map[string]bool{"ProjectName": true})
	s := p.Options.Settings()
	s.CPUIdleFloor, s.MaxSandbox, s.MaxAgents, s.MemoryFloorMB, s.LoadCap = 10, 5, 7, 2048, 18
	if _, err := f.b.SetProjectSettings(ctx, "dp", s, "ann", p.Version); err != nil {
		t.Fatal(err)
	}
	got := continueStartedWith(t, f, started)
	if got.CPUIdleFloor != 10 || got.MaxSandbox != 5 || got.MaxAgents != 7 || got.MemoryFloorMB != 2048 || got.LoadCap != 18 {
		t.Fatalf("continued with cpu_idle_floor %v, max_sandbox %d, max_agents %d, memory_floor_mb %d, load_cap %v; "+
			"want the project's 10, 5, 7, 2048 and 18", got.CPUIdleFloor, got.MaxSandbox, got.MaxAgents, got.MemoryFloorMB, got.LoadCap)
	}
	gate := capacityGate(got, nil, nil, slog.New(slog.DiscardHandler), 16)
	busy := capacity.Reading{FreeMemory: capacity.Unknown, Load: 25.04, CPUIdle: 91}
	if v := gate.Limits.Check(busy, 0, 0); !v.OK() {
		t.Fatalf("continued run's gate = %+v; want CPU idle checked, not the load average", v)
	}
	// The continued run's tuner keeps the project's settings, as nothing
	// changed since the continue.
	live := &fakeLive{}
	tune, err := projectTuner(ctx, f.st, got, pack.Default(), live, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tune(ctx); err != nil {
		t.Fatal(err)
	}
	if live.cpuIdleFloor != 10 || live.sandboxes != 5 || live.memoryFloorMB != 2048 || live.loadCap != 18 {
		t.Fatalf("live capacity after the continue = %+v, want the project's", live)
	}
}

// A setting given with the run on top of its project is kept on a
// continue while the project's stays as it was, as the live tuner keeps it.
func TestContinueRunKeepsSettingsGivenWithTheRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, checked(t, api.Project{Name: "dp", Options: api.RunOptions{GitHubRepo: "acme/dp", Repo: "/r",
		LoadCap: 16}})); err != nil {
		t.Fatal(err)
	}
	p, err := f.b.Project(ctx, "dp")
	if err != nil {
		t.Fatal(err)
	}
	started := cli.RunOptions{ProjectName: "dp", LoadCap: 30}.WithProject(p, map[string]bool{"ProjectName": true, "LoadCap": true})
	s := p.Options.Settings()
	s.CPUIdleFloor = 10
	if _, err := f.b.SetProjectSettings(ctx, "dp", s, "ann", p.Version); err != nil {
		t.Fatal(err)
	}
	got := continueStartedWith(t, f, started)
	if got.LoadCap != 30 || got.CPUIdleFloor != 10 {
		t.Fatalf("continued with load_cap %v, cpu_idle_floor %v; want the run's own 30 and the project's new 10", got.LoadCap, got.CPUIdleFloor)
	}
}

// A run an older afm kept without its project's settings takes the
// project's capacity as it is now.
func TestContinueRunWithoutKeptProjectSettings(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	keepProject(t, f.st, "dp", cli.RunOptions{GitHubRepo: "acme/dp", CPUIdleFloor: 10, LoadCap: 16, MaxAgents: 4})
	started := cli.RunOptions{ProjectName: "dp", GitHubRepo: "acme/dp", LoadCap: 16, MaxAgents: 6, ReviewRounds: 2}
	got := continueStartedWith(t, f, started)
	if got.CPUIdleFloor != 10 || got.MaxAgents != 4 || got.ReviewRounds != 2 {
		t.Fatalf("continued with cpu_idle_floor %v, max_agents %d, review_rounds %d; want the project's capacity 10 and 4, "+
			"and the run's own review rounds 2", got.CPUIdleFloor, got.MaxAgents, got.ReviewRounds)
	}
}
