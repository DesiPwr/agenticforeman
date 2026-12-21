package app

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventPlanFailed is recorded under planSubject when the architect's plan
// of a run fails before it is recorded; its body is the error.
const EventPlanFailed = "plan_failed"

// stoppedEarly is why a run's plan failed when afm recorded no error, as
// with a run stopped while it planned, or planned by an older afm.
const stoppedEarly = "planning ended before a plan was recorded"

// unsavedPlan is the plan page of run r, whose plan is not recorded: the
// plan so far while it is being made, else the plan that failed, with why.
func (b *backend) unsavedPlan(ctx context.Context, r store.Run) (api.PlanView, error) {
	pr, err := plan.ReadProgress(ctx, b.st, r.ID)
	if err != nil {
		return api.PlanView{}, err //nolint:wrapcheck // it names the run
	}
	v := api.PlanView{State: unsavedState(r), CreatedAt: r.StartedAt, Progress: toProgress(pr, r)}
	if v.State == api.PlanFailed {
		if v.Error, err = b.planFailure(ctx, r.ID); err != nil {
			return api.PlanView{}, err
		}
	}
	ds, err := b.st.ListDecisions(ctx, r.ID)
	if err != nil {
		return api.PlanView{}, err //nolint:wrapcheck // store errors say what failed
	}
	for _, d := range ds {
		v.Decisions = append(v.Decisions, toDecision(d))
	}
	if v.Run, err = b.fullRun(ctx, r); err != nil {
		return api.PlanView{}, err
	}
	return v, nil
}

// planFailure is why run runID's plan failed, as recorded, else stoppedEarly.
func (b *backend) planFailure(ctx context.Context, runID int64) (string, error) {
	evs, err := b.st.ListSubjectEvents(ctx, runID, planSubject, EventPlanFailed)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if len(evs) == 0 {
		return stoppedEarly, nil
	}
	return evs[len(evs)-1].Body, nil
}

func toProgress(pr plan.Progress, r store.Run) *api.PlanProgress {
	out := &api.PlanProgress{Planned: pr.Planned, Total: pr.Total, Question: pr.Question, StartedAt: r.StartedAt}
	for _, t := range pr.Tickets {
		out.Tickets = append(out.Tickets, api.PlanningTicket{Key: t.Key, Repo: t.Repo, RepoWhy: t.RepoWhy, Produces: t.Produces, Consumes: t.Consumes, Size: t.Size,
			BuildsOn: t.BuildsOn, Held: t.Held, At: t.At})
	}
	return out
}

// unsavedState is where the plan of run r stands while none is recorded:
// being made while r is planned, failed once r stopped, and closed for a
// run that went on without one, as an older afm's might.
func unsavedState(r store.Run) string {
	switch r.State {
	case store.RunPlanned:
		return api.PlanPlanning
	case store.RunStopped:
		return api.PlanFailed
	}
	return api.PlanClosed
}

// runPlanState is where run r's plan stands: as unsavedState says before
// it is recorded, else as planState says.
func (b *backend) runPlanState(ctx context.Context, r store.Run) (string, error) {
	saved, err := b.st.GetPlan(ctx, r.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return unsavedState(r), nil
	case err != nil:
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	st, err := b.planState(ctx, r, saved)
	return st.state, err
}
