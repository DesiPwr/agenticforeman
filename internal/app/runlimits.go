package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The project said builders 6 and max_agents 8, yet afm plan printed "of
// 4" and the run kept afm's defaults, 4 builders and 6 agents. A run's
// options kept with its plan are a snapshot taken when the plan was made;
// a limit left at zero there is the project's when the run starts, as when
// no flag is given.

// Likewise the project named make e2e local-only after the run's options
// were kept, so a resume's rerun or a continue waited for a GitHub check
// no pull request runs. The project's local-only checks as they stand now
// are added to the run's own.

// withProjectLimits is o with each agent limit it leaves at zero
// (builders, QA, reviewers, max_agents) taken from its kept project, as it
// stands now, and the project's local-only checks added to its own, each
// once, with its named one-test commands and repeat cap; o itself when it names no project, or one not kept, which the
// run's own checks refuse. A project that cannot be read is an error.
func withProjectLimits(ctx context.Context, st *store.Store, o api.RunOptions) (api.RunOptions, error) {
	if o.ProjectName == "" {
		return o, nil
	}
	sp, err := st.GetProject(ctx, o.ProjectName)
	if errors.Is(err, store.ErrNotFound) {
		return o, nil
	}
	if err != nil {
		return o, fmt.Errorf("read project %s's agent limits and local-only checks: %w", o.ProjectName, err)
	}
	p, err := toProject(sp)
	if err != nil {
		return o, err
	}
	for _, f := range []struct {
		run  *int
		kept int
	}{{&o.Builders, p.Options.Builders}, {&o.QA, p.Options.QA}, {&o.Reviewers, p.Options.Reviewers}, {&o.MaxAgents, p.Options.MaxAgents}} {
		if *f.run == 0 {
			*f.run = f.kept
		}
	}
	o.CILocalOnly = onceEach(o.CILocalOnly, p.Options.CILocalOnly)
	o.TestCommands = underOwn(o.TestCommands, p.Options.TestCommands)
	o.CheckRepeatMax = cmp.Or(o.CheckRepeatMax, p.Options.CheckRepeatMax)
	return o, nil
}

// underOwn is a run's named one-test commands with each of its project's
// it does not name added, so a command named on the project after the run
// was planned still reaches its builders.
func underOwn(own, project map[string]string) map[string]string {
	if len(project) == 0 {
		return own
	}
	out := maps.Clone(project)
	maps.Copy(out, own)
	return out
}

// planStartOptions are the options run runID starts with once its plan is
// approved, with its project's limits filled in; ok is false when the plan
// kept none.
func planStartOptions(ctx context.Context, st *store.Store, runID int64) (api.RunOptions, bool, error) {
	ps, err := st.PlanStart(ctx, runID)
	if errors.Is(err, store.ErrNotFound) {
		return api.RunOptions{}, false, nil
	}
	if err != nil {
		return api.RunOptions{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	var o api.RunOptions
	if err := json.Unmarshal([]byte(ps.Options), &o); err != nil {
		return api.RunOptions{}, false, fmt.Errorf("read run %d's plan start options: %w", runID, err)
	}
	o, err = withProjectLimits(ctx, st, o)
	return o, err == nil, err
}
