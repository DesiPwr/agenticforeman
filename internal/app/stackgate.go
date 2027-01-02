package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// withStack has a run's capacity checks read Docker's memory before each
// ticket, when its tickets have stacks: on a Mac, Docker's VM is capped
// below the Mac's memory, so a stack can fail to fit while the Mac has
// room. Each stack is planned for at the recipe's memory or the repo's
// measured peak, whichever is larger.
func withStack(g *capacity.Gate, o cli.RunOptions, p pack.Pack, st *store.Store) {
	if len(o.Compose) == 0 {
		return
	}
	g.Docker = dockerReader{}
	if r, ok := p.Recipe(o.GitHubRepo); ok {
		g.Limits.StackMemory = r.Memory
	}
	g.StackPeak = func(ctx context.Context) int64 {
		// A repo never measured has no peak; any other failure only
		// leaves the recipe's figure to plan for.
		n, err := st.StackPeak(ctx, o.GitHubRepo)
		if err != nil {
			return 0
		}
		return n
	}
}

// dockerReader reads Docker's memory with the docker CLI for the capacity
// checks.
type dockerReader struct{}

func (dockerReader) ReadDocker(ctx context.Context) (capacity.DockerMemory, error) {
	m, err := resources.Docker{}.Memory(ctx)
	if err != nil {
		return capacity.DockerMemory{}, err //nolint:wrapcheck // docker errors name the command
	}
	return capacity.DockerMemory{Total: m.TotalBytes, Used: m.UsedBytes, Checks: checksIn(m)}, nil
}

// checksIn are the in-stack checks' containers in m, each under its stack's
// Compose project.
func checksIn(m resources.DockerMemory) []capacity.RunningMemory {
	var out []capacity.RunningMemory
	for _, c := range m.Containers {
		if project, ok := sandbox.CheckProject(c.Name); ok {
			out = append(out, capacity.RunningMemory{Stack: project, Used: c.Bytes})
		}
	}
	return out
}
