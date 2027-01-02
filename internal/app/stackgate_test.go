package app

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// A run with a stack checks Docker before each ticket, planning for the
// recipe's memory or the repo's measured peak, whichever is larger.
func TestStackGateReadsDockerForARunWithAStack(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	p := pack.Pack{Stacks: []pack.Recipe{{Name: "pipes", Repo: "acme/pipes", Memory: 5 << 30}}}
	o := cli.RunOptions{GitHubRepo: "acme/pipes", Compose: []string{"c.yaml"}}

	g := &capacity.Gate{}
	withStack(g, o, p, f.b.st)
	if g.Docker == nil || g.Limits.StackMemory != 5<<30 || g.StackPeak == nil {
		t.Fatalf("gate = %+v, want Docker read and the recipe's 5 GiB planned for", g)
	}
	if n := g.StackPeak(ctx); n != 0 {
		t.Errorf("peak before any was measured = %d, want 0", n)
	}
	if err := f.b.st.RecordStackPeak(ctx, "acme/pipes", "one", 6<<30); err != nil {
		t.Fatal(err)
	}
	if n := g.StackPeak(ctx); n != 6<<30 {
		t.Errorf("peak = %d, want the measured 6 GiB", n)
	}

	none := &capacity.Gate{}
	withStack(none, cli.RunOptions{GitHubRepo: "acme/pipes"}, p, f.b.st)
	if none.Docker != nil {
		t.Error("a run with no stack reads Docker")
	}
}

// A run's sampler reads Docker for the Resources page and keeps each new
// stack peak for the run's repo.
func TestRunSamplerReadsDockerAndKeepsPeaks(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	stacks := fixedStacks{sandboxProject(f.run.ID, "DEV-28"): {MemoryBytes: 3 << 30}}
	s, err := runSampler(f.st, f.run.ID, samplerDeps{Stack: true, Repo: "acme/pipes", Procs: fixedProcs{}, Stacks: stacks,
		Docker: dockerOf(8 << 30)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine.Docker == nil || got.Machine.Docker.TotalBytes != 8<<30 {
		t.Errorf("Docker = %+v, want 8 GiB", got.Machine.Docker)
	}
	if n, err := f.b.st.StackPeak(ctx, "acme/pipes"); err != nil || n != 3<<30 {
		t.Errorf("kept peak = %d, %v; want 3 GiB", n, err)
	}
}
