package app

import (
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// Pools start from the defaults; the pack changes them, and run options
// change the maximums and the cap over both.
func TestRunPools(t *testing.T) {
	t.Parallel()
	withCrew := func(crew map[string]int) pack.Pack {
		p := pack.Default()
		p.Crew = crew
		return p
	}
	for name, tc := range map[string]struct {
		o    cli.RunOptions
		p    pack.Pack
		want scheduler.Pools
	}{
		"defaults": {cli.RunOptions{}, pack.Default(), scheduler.DefaultPools()},
		"--builders is the builder maximum": {cli.RunOptions{Builders: 2}, pack.Default(), scheduler.Pools{
			Builder: scheduler.Pool{Min: 1, Max: 2}, QA: scheduler.Pool{Max: 2}, Reviewer: scheduler.Pool{Max: 1}, MaxAgents: 6}},
		"the pack's crew": {cli.RunOptions{}, withCrew(map[string]int{
			"builder_min": 2, "builder_max": 3, "qa_min": 1, "qa_max": 1, "reviewer_min": 1, "reviewer_max": 1, "max_agents": 8,
		}), scheduler.Pools{Builder: scheduler.Pool{Min: 2, Max: 3}, QA: scheduler.Pool{Min: 1, Max: 1},
			Reviewer: scheduler.Pool{Min: 1, Max: 1}, MaxAgents: 8}},
		"options over the pack": {cli.RunOptions{Builders: 4, QA: 2, Reviewers: 2, MaxAgents: 10},
			withCrew(map[string]int{"builder_max": 3, "qa_max": 1, "max_agents": 8}), scheduler.Pools{
				Builder: scheduler.Pool{Min: 1, Max: 4}, QA: scheduler.Pool{Max: 2}, Reviewer: scheduler.Pool{Max: 2}, MaxAgents: 10}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := runPools(tc.o, tc.p); got != tc.want {
				t.Errorf("runPools = %+v, want %+v", got, tc.want)
			}
		})
	}
}
