package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runPlace is where a run shows on Home as far as afm's own records say:
// home is the card, or "" when only the tracker can say, from keys, the
// run's tickets.
type runPlace struct {
	run  store.Run
	home string
	keys []string
}

// placeRun is where r shows on Home: under the epic its plan's tickets
// name in the tracker, the one most of them name, so a run started with a
// ticket's key shows under that ticket's epic; else under the project the
// run was started with, unless it was started with none or with one of its
// own tickets' keys, as runs planned before plans named the epic were.
func (b *backend) placeRun(ctx context.Context, r store.Run) (runPlace, error) {
	keys, named, err := b.homeKeys(ctx, r)
	if err != nil {
		return runPlace{}, err
	}
	pl := runPlace{run: r, home: named, keys: keys}
	if pl.home == "" && r.Epic != "" && !slices.Contains(keys, r.Epic) {
		pl.home = r.Epic
	}
	return pl, nil
}

// homeKeys are the keys of r's tickets, from its plan, or from those it
// saved when it has none, and the epic most of its plan's tickets name.
func (b *backend) homeKeys(ctx context.Context, r store.Run) ([]string, string, error) {
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		ts, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, "", err //nolint:wrapcheck // the store says what it was doing
		}
		keys := make([]string, len(ts))
		for i, t := range ts {
			keys[i] = t.Key
		}
		return keys, "", nil
	}
	if err != nil {
		return nil, "", err //nolint:wrapcheck // the store says what it was doing
	}
	keys, err := planKeys(saved)
	if err != nil {
		return nil, "", err
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	projects := make([]string, len(p.Tickets))
	for i, t := range p.Tickets {
		projects[i] = t.Project
	}
	return keys, mostNamed(projects), nil
}

// trackerHome is the epic most of keys are in, as epics says the tracker
// reported, else the project the run was started with.
func (pl runPlace) trackerHome(epics map[string]string) string {
	named := make([]string, len(pl.keys))
	for i, k := range pl.keys {
		named[i] = epics[k]
	}
	return cmp.Or(mostNamed(named), pl.run.Epic)
}

// mostNamed is the name most often given, the first given on a tie; ""
// when none is given.
func mostNamed(names []string) string {
	counts := map[string]int{}
	best := ""
	for _, n := range names {
		if n == "" {
			continue
		}
		counts[n]++
		if counts[n] > counts[best] {
			best = n
		}
	}
	return best
}

// cardStage is where a card on Home stands: planning while a plan of it is
// being made, building only while a run of it runs, plan waiting for
// approval while a plan of it waits, and otherwise no run going, with what
// its runs did. A followed epic's other stages are kept.
func (b *backend) cardStage(ctx context.Context, c *api.HomeEpic, e api.Epic, runs []store.Run) error {
	if c.Followed && c.Stage != api.EpicBuilding {
		return nil
	}
	planning, err := b.anyPlanning(ctx, runs)
	if err != nil {
		return err
	}
	switch {
	case e.Planning || planning:
		c.Stage = api.EpicPlanning
	case slices.ContainsFunc(runs, func(r store.Run) bool { return r.State == store.RunRunning }):
		c.Stage = api.EpicBuilding
	case slices.ContainsFunc(c.NeedsMe.Items, func(it api.NeedItem) bool { return it.Kind == api.NeedPlan }):
		c.Stage = api.EpicPlanWaiting
	default:
		newest, err := b.newestIn(ctx, runs)
		if err != nil {
			return err
		}
		states := make([]string, len(newest))
		for i, o := range newest {
			states[i] = o.ticket.State
		}
		c.Stage, c.Outcome = api.EpicNoRun, runsOutcome(states)
	}
	return nil
}

// anyPlanning says whether the plan of any of runs is being made.
func (b *backend) anyPlanning(ctx context.Context, runs []store.Run) (bool, error) {
	for _, r := range runs {
		if r.State != store.RunPlanned {
			continue
		}
		st, err := b.runPlanState(ctx, r)
		if err != nil || st == api.PlanPlanning {
			return st == api.PlanPlanning, err
		}
	}
	return false, nil
}

// runsOutcome says what runs did from their tickets' states, each ticket
// once: "4 of 4 merged" when every one merged, else each count that is not
// zero, as "2 merged, 1 stopped".
func runsOutcome(states []string) string {
	if len(states) == 0 {
		return "no tickets built"
	}
	var merged, review, held, stopped, notBuilt int
	for _, s := range states {
		switch s {
		case scheduler.StateDone:
			merged++
		case scheduler.StateReview:
			review++
		case scheduler.StateHeld:
			held++
		case scheduler.StateStalled, scheduler.StateInterrupted, scheduler.StateClosed:
			stopped++
		default:
			notBuilt++
		}
	}
	if merged == len(states) {
		return fmt.Sprintf("%d of %d merged", merged, merged)
	}
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{merged, "merged"}, {review, plural(review, "waits", "wait") + " to merge"}, {held, "held"}, {stopped, "stopped"}, {notBuilt, "not built"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	return strings.Join(parts, ", ")
}
