package scheduler

import (
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// WorkOrder is a ticket's part of the approved plan, and what its builder
// is told of the run's contracts, as the conductor's own builder would be
// surfaces, the contracts it must write first, those it builds against as
// they are on the base, and those frozen in another repo of the run.
type WorkOrder struct {
	Produces []string
	Consumes []string
	Surfaces []string
	// Earlier is the ticket's earlier work the worker builds on, nil when
	// it has none.
	Earlier *Earlier
	// Note is a person's note given with the ticket's latest resume, for a
	// ticket with no earlier work; Earlier carries it otherwise.
	Note string
	// Repo is the repo the ticket is built in, owner/name, as the plan
	// stands, tickets that joined the run included; empty for the run's own.
	Repo string

	contracts []store.Surface
	onBase    []baseSurface
	elsewhere []store.ContractVersion
}

// Brief is the builder's role for the ordered ticket key on branch, with
// the repo's commit shape: the conductor's own brief, its stack aside,
// which only the machine building it knows.
func (o WorkOrder) Brief(key, branch, commitShape string) string {
	return builderBrief(sandbox.Sandbox{Key: key, Branch: branch}, commitShape, o.contracts, o.onBase) + frozenElsewhereBrief(o.elsewhere) +
		earlierBrief(o.Earlier) + noteBrief(o.Note)
}

// OrderedWorkers are Workers that take a ticket's work order. The
// scheduler builds on a worker through BuildOrdered when its Workers have
// it, else through Build.
type OrderedWorkers interface {
	BuildOrdered(ctx context.Context, machine string, t tracker.Ticket, o WorkOrder) (github.PR, error)
}

// ReviewingWorkers are Workers that can run a ticket's review gate alone
// on its branch as pushed, with no builder. The scheduler places
// a review through Review when a ticket's next step is its review.
type ReviewingWorkers interface {
	Review(ctx context.Context, machine string, t tracker.Ticket, o WorkOrder) (github.PR, error)
}

// buildOn builds t on machine through the run's Workers, with its work
// order, and in it c, its earlier work, and the note of r, the person's
// resume it takes, when they take one. Earlier work whose next step is its
// review has the review placed there instead, when the Workers can.
func (s *Scheduler) buildOn(ctx context.Context, machine string, t tracker.Ticket, c *carried, r *store.Resume) (github.PR, error) {
	ow, ok := s.d.Workers.(OrderedWorkers)
	if !ok {
		return s.d.Workers.Build(ctx, machine, t) //nolint:wrapcheck // the caller says which ticket and machine
	}
	o, err := s.orderOf(ctx, t, c, r)
	if err != nil {
		return github.PR{}, err
	}
	if rw, ok := s.d.Workers.(ReviewingWorkers); ok && c != nil && c.review {
		s.log.Info("the ticket's next step is its review, so its worker reviews it and builds nothing", "ticket", t.Key, "machine", machine)
		return rw.Review(ctx, machine, t, o) //nolint:wrapcheck // as above
	}
	return ow.BuildOrdered(ctx, machine, t, o) //nolint:wrapcheck // as above
}

// orderOf is t's work order, with c, its earlier work, and the note of r,
// the person's resume it takes, when they take one.
func (s *Scheduler) orderOf(ctx context.Context, t tracker.Ticket, c *carried, r *store.Resume) (WorkOrder, error) {
	o, err := s.workOrder(ctx, t)
	if err != nil {
		return o, err
	}
	o.Earlier = s.earlierWork(ctx, t.Key, c)
	switch note := resumedNote(r); {
	case note == "":
	case o.Earlier != nil:
		// Newer than any note in the events earlierWork read, as no run
		// has taken it yet.
		o.Earlier.Note = note
	default:
		o.Note = note
	}
	return o, nil
}

// workOrder is t's part of the approved plan and its contracts.
func (s *Scheduler) workOrder(ctx context.Context, t tracker.Ticket) (WorkOrder, error) {
	o := WorkOrder{Repo: s.repoOf(t.Key)}
	if p, ok := s.planNow().(plan.Plan); ok {
		if e, ok := p.Ticket(t.Key); ok {
			o.Produces, o.Consumes = slices.Clone(e.Produces), slices.Clone(e.Consumes)
			o.Surfaces = surfacePaths(p, e)
		}
	}
	var err error
	if o.contracts, err = s.contractsToWrite(ctx, t); err != nil {
		return o, err
	}
	if o.onBase, err = s.builtOnBase(ctx, t.Key); err != nil {
		return o, err
	}
	o.elsewhere, err = s.frozenElsewhere(ctx, t.Key)
	return o, err
}

// surfacePaths are the paths of the surfaces e produces and consumes, each
// once, in the plan's order of surfaces.
func surfacePaths(p plan.Plan, e plan.Entry) []string {
	names := slices.Concat(e.Produces, e.Consumes)
	var out []string
	for _, sf := range p.Surfaces {
		if sf.Repo != "" && e.Repo != "" && sf.Repo != e.Repo {
			continue
		}
		if !slices.Contains(names, sf.Name) {
			continue
		}
		for _, path := range sf.Paths {
			if !slices.Contains(out, path) {
				out = append(out, path)
			}
		}
	}
	return out
}
