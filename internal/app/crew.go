package app

import (
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// runPools are a run's role pools: afm's defaults, then the pack's [crew],
// then the run options, of which a zero keeps what came before. The
// scheduler says whether the result is workable.
func runPools(o cli.RunOptions, p pack.Pack) scheduler.Pools {
	pools := scheduler.DefaultPools()
	fields := map[string]*int{
		"builder_min": &pools.Builder.Min, "builder_max": &pools.Builder.Max,
		"qa_min": &pools.QA.Min, "qa_max": &pools.QA.Max,
		"reviewer_min": &pools.Reviewer.Min, "reviewer_max": &pools.Reviewer.Max,
		"max_agents": &pools.MaxAgents,
	}
	for key, n := range p.Crew {
		if f, ok := fields[key]; ok {
			*f = n
		}
	}
	for _, opt := range []struct {
		n   int
		key string
	}{{o.Builders, "builder_max"}, {o.QA, "qa_max"}, {o.Reviewers, "reviewer_max"}, {o.MaxAgents, "max_agents"}} {
		if opt.n > 0 {
			*fields[opt.key] = opt.n
		}
	}
	return pools
}
