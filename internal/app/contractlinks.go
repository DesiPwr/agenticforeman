package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// listToPlan lists the tickets to plan, without the blocks links an
// earlier run of the epic wrote for contract waits.
func listToPlan(ctx context.Context, st *store.Store, o cli.PlanOptions, tr readyLister) (tracker.ReadySet, error) {
	set, err := tr.ListReady(ctx, tracker.Query{Team: o.Team, Project: o.Project, State: o.ReadyState, Keys: o.Tickets})
	if err != nil {
		return set, fmt.Errorf("list tickets to plan: %w", err)
	}
	if set, err = withUnheldInProgress(ctx, st, o, tr, set); err != nil {
		return set, err
	}
	return withoutContractLinks(ctx, st, o.Project, set)
}

// withoutContractLinks is set without the blocks links an earlier run of
// the epic wrote for contract waits, as v0.1.114 did: each plan records the
// links it wrote with why, so they are known as afm's. Planned again, they
// would become dependencies and turn a wait for a frozen contract into a
// wait for its writer to merge. A link a person wrote is still a
// blocker.
func withoutContractLinks(ctx context.Context, st *store.Store, epic string, set tracker.ReadySet) (tracker.ReadySet, error) {
	links, err := epicContractLinks(ctx, st, epic, 0)
	if err != nil {
		return set, err
	}
	return set.Without(plan.Plan{EarlierContractLinks: links}.ContractLink), nil
}

// withEarlierContractLinks is p, the plan of run r, carrying the contract
// links earlier runs of its epic wrote, so the scheduler does not read
// them back as blockers either: r's own plan records none, as afm no
// longer writes them. They are saved with the plan, so a ticket joining
// the run, whose joiner reloads the saved plan, keeps them. One that
// cannot be read or saved is logged; the run builds either way.
func withEarlierContractLinks(ctx context.Context, st *store.Store, r store.Run, p plan.Plan, log *slog.Logger) plan.Plan {
	links, err := epicContractLinks(ctx, st, r.Epic, r.ID)
	if err != nil {
		log.Warn("read the contract links earlier runs of the epic wrote", "run", r.ID, "err", err)
		return p
	}
	p.EarlierContractLinks = links
	body, err := json.Marshal(p)
	if err == nil {
		err = st.OrderLinkedPlan(ctx, r.ID, string(body))
	}
	if err != nil {
		log.Warn("save the contract links earlier runs of the epic wrote", "run", r.ID, "err", err)
	}
	return p
}

// epicContractLinks are the links every run of epic but except recorded
// writing for contract waits.
func epicContractLinks(ctx context.Context, st *store.Store, epic string, except int64) ([]plan.OrderLink, error) {
	runs, err := st.EpicRuns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read the links earlier runs of %s wrote: %w", epic, err)
	}
	var links []plan.OrderLink
	for _, r := range runs {
		if r.ID == except {
			continue
		}
		saved, err := st.GetPlan(ctx, r.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the links run %d wrote: %w", r.ID, err)
		}
		p, err := plan.Load(saved.Body)
		if err != nil {
			return nil, fmt.Errorf("read the links run %d wrote: %w", r.ID, err)
		}
		links = append(links, p.OrderLinks...)
	}
	return plan.Plan{EarlierContractLinks: links}.ContractLinks(), nil
}
