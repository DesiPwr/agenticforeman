package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EpicPerformance is the performance of every run of an epic, read from the
// store alone, or an error wrapping api.ErrNotFound when it has none.
func (b *backend) EpicPerformance(ctx context.Context, epic string) (api.EpicPerformance, error) {
	runs, err := b.st.EpicRuns(ctx, epic)
	if err != nil {
		return api.EpicPerformance{}, err //nolint:wrapcheck // store errors say what failed
	}
	if len(runs) == 0 {
		return api.EpicPerformance{}, fmt.Errorf("epic %s has no runs: %w", epic, api.ErrNotFound)
	}
	slices.Reverse(runs) // oldest first
	ep := api.EpicPerformance{Epic: epic, Runs: []int64{}}
	var prs []perfRun
	for _, r := range runs {
		pr, err := b.perfRun(ctx, r)
		if err != nil {
			return api.EpicPerformance{}, err
		}
		prs = append(prs, pr)
		ep.Runs = append(ep.Runs, r.ID)
	}
	ep.Performance = buildPerformance(prs)
	ep.Text, ep.Markdown = epicPerfPage(ep, textPage{}), epicPerfPage(ep, markdownPage{})
	return ep, nil
}

// perfRun reads one run's performance inputs from the store.
func (b *backend) perfRun(ctx context.Context, r store.Run) (perfRun, error) {
	in := reportInput{run: r}
	var err error
	if in.tickets, err = b.st.ListTickets(ctx, r.ID); err != nil {
		return perfRun{}, err //nolint:wrapcheck // store errors say what failed
	}
	if in.events, err = b.st.ListEvents(ctx, r.ID, 0); err != nil {
		return perfRun{}, err //nolint:wrapcheck // store errors say what failed
	}
	totals, err := b.st.UsageTotals(ctx, r.ID)
	if err != nil {
		return perfRun{}, err //nolint:wrapcheck // store errors say what failed
	}
	in.usage = sumUsage(totals)
	if in.samples, err = b.samples(ctx, r.ID); err != nil {
		return perfRun{}, err
	}
	if err := b.perfExtras(ctx, &in); err != nil {
		return perfRun{}, err
	}
	return in.perf(), nil
}

// perfExtras fills in what only the performance section reads: the run's
// agent sessions and the builders and agents it allowed.
func (b *backend) perfExtras(ctx context.Context, in *reportInput) error {
	var err error
	if in.sessions, err = b.st.ListSessions(ctx, in.run.ID); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	in.builders, in.maxAgents, err = b.allowedAgents(ctx, in.run.ID)
	return err
}

// allowedAgents are the most builders and agents a run allowed: its own
// options, else afm's default pools. A pack's [crew] is not in the store,
// so a run that left them to the pack reads the defaults.
func (b *backend) allowedAgents(ctx context.Context, runID int64) (builders, maxAgents int, err error) {
	return allowedAgents(ctx, b.st, runID)
}

// allowedAgents is backend.allowedAgents for a store of its own.
func allowedAgents(ctx context.Context, st *store.Store, runID int64) (builders, maxAgents int, err error) {
	pools := scheduler.DefaultPools()
	rs, err := st.RunStart(ctx, runID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Not started yet: the limits it will start with, those its plan
		// kept with its project's filled in.
		o, ok, err := planStartOptions(ctx, st, runID)
		if err != nil || !ok {
			return pools.Builder.Max, pools.MaxAgents, err
		}
		return pick(o.Builders, pools.Builder.Max), pick(o.MaxAgents, pools.MaxAgents), nil
	case err != nil:
		return 0, 0, err //nolint:wrapcheck // store errors say what failed
	}
	var o api.RunOptions
	if err := json.Unmarshal([]byte(rs.Options), &o); err != nil {
		return 0, 0, fmt.Errorf("read run %d's options: %w", runID, err)
	}
	return pick(o.Builders, pools.Builder.Max), pick(o.MaxAgents, pools.MaxAgents), nil
}

// pick is n when it is set, else the default.
func pick(n, def int) int {
	if n > 0 {
		return n
	}
	return def
}

// epicPerfPage is an epic's performance as a page of its own.
func epicPerfPage(ep api.EpicPerformance, p page) string {
	ids := make([]string, len(ep.Runs))
	for i, id := range ep.Runs {
		ids[i] = fmt.Sprint(id)
	}
	return p.title("Epic "+ep.Epic+": performance", fmt.Sprintf("over %d runs: %s", len(ep.Runs), strings.Join(ids, ", "))) +
		performancePage(ep.Performance, p)
}
