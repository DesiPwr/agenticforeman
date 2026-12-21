package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// plannedEntry is key's entry in run r's plan, when the run keeps no record
// of the ticket: a run makes a ticket's record only when it starts building
// it. ok is false when the plan does not list key or the run has no plan;
// miss is then the error the ticket lookup gave, which names the run.
func (b *backend) plannedEntry(ctx context.Context, r store.Run, key string, miss error) (plan.Plan, plan.Entry, error) {
	saved, err := b.st.GetPlan(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) {
		return plan.Plan{}, plan.Entry{}, miss
	}
	if err != nil {
		return plan.Plan{}, plan.Entry{}, err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return plan.Plan{}, plan.Entry{}, fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	e, ok := p.Ticket(key)
	if !ok {
		return plan.Plan{}, plan.Entry{}, miss
	}
	return p, e, nil
}

// ticketOrPlanned is the run ref names, when key is one of its tickets or
// in its plan; otherwise the ticket lookup's not-found error.
func (b *backend) ticketOrPlanned(ctx context.Context, ref api.RunRef, key string) (store.Run, bool, error) {
	r, _, err := b.ticket(ctx, ref, key)
	if !errors.Is(err, api.ErrNotFound) || r.ID == 0 {
		return r, false, err
	}
	if _, _, err := b.plannedEntry(ctx, r, key, err); err != nil {
		return store.Run{}, false, err
	}
	return r, true, nil
}

// planned is the plan's view of key, or miss when run r's plan does not
// list it.
func (b *backend) planned(ctx context.Context, r store.Run, key string, miss error) (api.Ticket, error) {
	p, e, err := b.plannedEntry(ctx, r, key, miss)
	if err != nil {
		return api.Ticket{}, err
	}
	return b.plannedTicket(ctx, r, p, e), nil
}

// plannedTicket is the plan's view of a ticket no run has started building,
// with its criteria and link read from the tracker when it can be.
func (b *backend) plannedTicket(ctx context.Context, r store.Run, p plan.Plan, e plan.Entry) api.Ticket {
	// Lists are [] when empty, so a client reads them as the plan page does.
	// A plan saved before tickets carried a repo has none: the run's then.
	pt := api.PlannedTicket{Summary: e.Title, Criteria: []string{}, Repo: cmp.Or(e.Repo, r.Repo), Project: e.Project, Role: e.Role, Size: e.Size,
		Produces: orEmpty(e.Produces), Consumes: orEmpty(e.Consumes), DependsOn: orEmpty(e.DependsOn), BuildsOn: orEmpty(e.BuildsOn),
		WaitsForTickets: orEmpty(e.WaitsForTickets), WaitsForContracts: orEmpty(e.WaitsForContracts), BuildsOnBase: orEmpty(e.BuildsOnBase),
		Waits: orEmpty(p.Waits(e.Key)), Order: slices.Index(p.Order, e.Key) + 1, Of: len(p.Order)}
	t, err := b.trackerTicket(ctx, e.Key)
	switch {
	case err != nil:
		pt.CriteriaReason = "the tracker could not be read: " + err.Error()
	case !tracker.HasCriteria(t.Description):
		pt.URL = t.URL
		pt.CriteriaReason = "the ticket's description has no Acceptance criteria list"
	default:
		pt.URL = t.URL
		pt.Criteria, pt.CriteriaSource = tracker.CriteriaItems(t.Description), "description"
	}
	return api.Ticket{RunID: r.ID, Key: e.Key, State: api.TicketPlanned, Planned: &pt}
}

// trackerTicket reads key from the pack's tracker, waiting no longer than
// the ticket page's tracker call does.
func (b *backend) trackerTicket(ctx context.Context, key string) (tracker.Ticket, error) {
	ctx, cancel := context.WithTimeout(ctx, trackerWait)
	defer cancel()
	tr, err := b.cfg.Tracker()
	if err != nil {
		return tracker.Ticket{}, err
	}
	return tr.Get(ctx, key) //nolint:wrapcheck // the tracker's errors name the ticket
}
