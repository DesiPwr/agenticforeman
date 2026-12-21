package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventPlanStartFailed is recorded under planSubject when approving a plan
// could not start its run; its body says why.
const EventPlanStartFailed = "plan_start_failed"

// planRunOptions are the options the run of plan o starts with once
// approved: those o.Run gives, a kept project's filling in the rest, with
// the plan's own repos and bases, tickets, patterns and usage limit, so the run is
// of exactly what was planned. Options no run could start with are refused
// before the architect spends minutes on the plan.
func (b *backend) planRunOptions(ctx context.Context, o cli.PlanOptions) (cli.RunOptions, error) {
	ro := *o.Run
	if ro.ProjectName != "" {
		p, err := b.Project(ctx, ro.ProjectName)
		if err != nil {
			return cli.RunOptions{}, err
		}
		given := map[string]bool{}
		for _, f := range o.RunGiven {
			given[f] = true
		}
		ro = ro.WithProject(p, given)
	}
	ro.Project, ro.Team, ro.GitHubRepo = cmp.Or(o.Project, ro.Project), cmp.Or(o.Team, ro.Team), cmp.Or(o.GitHubRepo, ro.GitHubRepo)
	ro.Repo, ro.ReadyState, ro.Pack = cmp.Or(o.Repo, ro.Repo), cmp.Or(o.ReadyState, ro.ReadyState), cmp.Or(o.Pack, ro.Pack)
	ro.Base, ro.Remote = cmp.Or(o.Base, ro.Base), cmp.Or(o.Remote, ro.Remote)
	ro.UsageMax = cmp.Or(o.UsageMax, ro.UsageMax)
	ro.Tickets, ro.BuilderAllow, ro.OtherRepos = o.Tickets, o.BuilderAllow, o.OtherRepos
	// A person approves the plan; the run never approves its own.
	ro.AutoApprovePlan = false
	return b.checkedRun(ctx, ro)
}

// keepPlanStart keeps beside run r how it starts once its plan is
// approved, when the plan was made with run options.
func keepPlanStart(ctx context.Context, st *store.Store, r store.Run, o cli.PlanOptions) error {
	if o.Run == nil {
		return nil
	}
	body, err := json.Marshal(o.Run)
	if err != nil {
		return fmt.Errorf("encode run %d's options: %w", r.ID, err)
	}
	return st.SetPlanStart(ctx, store.PlanStart{RunID: r.ID, Options: string(body), ApproveOnly: o.ApproveOnly}) //nolint:wrapcheck // store errors say what failed
}

// startApproved starts the run of r's plan, just approved, with the
// options the plan was made with, and returns r as it now stands. A plan
// made with approve only starts nothing, and one made without run options
// starts only as an epic's build does. A run that cannot start is
// recorded on the plan's timeline and returned as the error.
func (b *backend) startApproved(ctx context.Context, r store.Run) (store.Run, error) {
	ps, err := b.st.PlanStart(ctx, r.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// The epic's page says why its run did not start; only a run left
		// unstarted for its options is the approval's to answer.
		if err := b.startEpicRun(ctx, r); errors.Is(err, errOptionsNotKept) {
			return r, err
		}
		return b.st.GetRun(ctx, r.ID) //nolint:wrapcheck // as below
	case err != nil:
		return r, err //nolint:wrapcheck // store errors say what failed
	case ps.ApproveOnly:
		return r, nil
	}
	if err := b.startPlanned(ctx, r, ps); err != nil {
		return r, errors.Join(err, b.event(ctx, r.ID, EventPlanStartFailed, planSubject, err.Error()))
	}
	return b.st.GetRun(ctx, r.ID) //nolint:wrapcheck // store errors say what failed
}

func (b *backend) startPlanned(ctx context.Context, r store.Run, ps store.PlanStart) error {
	var o cli.RunOptions
	if err := json.Unmarshal([]byte(ps.Options), &o); err != nil {
		return fmt.Errorf("read run %d's options: %w", r.ID, err)
	}
	// A plan approved with --project "" was kept without its project's
	// name; its run takes it, as one started with --use does.
	o, err := b.withRepoProject(ctx, o)
	if err != nil {
		return err
	}
	// afm run builds the latest planned run, so this one must be it.
	latest, err := b.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo)
	if err != nil || latest.ID != r.ID {
		return fmt.Errorf("run %d is not the plan afm run would build for %s in %s: %w", r.ID, o.Project, o.GitHubRepo, ErrRefused)
	}
	_, err = b.StartRun(ctx, o)
	return err
}

// startedRun is the run o asks for when this server already builds it, as
// approving its plan does, and no other plan of the project waits: afm
// run then follows it. A run asked for other tickets than its plan's is
// not this one.
func (b *backend) startedRun(ctx context.Context, o cli.RunOptions) (store.Run, bool, error) {
	// A continue names its own run, so it follows no other.
	if o.Project == "" || o.GitHubRepo == "" || o.Continue != 0 {
		return store.Run{}, false, nil
	}
	if _, err := b.st.LatestPlannedRun(ctx, o.Project, o.GitHubRepo); !errors.Is(err, store.ErrNotFound) {
		return store.Run{}, false, err //nolint:wrapcheck // nil when a plan waits
	}
	r, err := b.st.LatestShownRun(ctx, o.Project, o.GitHubRepo)
	if errors.Is(err, store.ErrNotFound) || err == nil && r.State != store.RunRunning {
		return store.Run{}, false, nil
	}
	if err != nil {
		return store.Run{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	b.mu.Lock()
	_, live := b.active[r.ID]
	b.mu.Unlock()
	if !live || len(o.Tickets) == 0 {
		return r, live, nil
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if err != nil {
		return store.Run{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return store.Run{}, false, fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	return r, sameKeys(p.Picked, o.Tickets), nil
}

// approvedText is what afm plan --approve adds once the plan is approved:
// the run it started, or that afm run builds it.
func approvedText(r store.Run) string {
	if r.State == store.RunRunning {
		return fmt.Sprintf("Started run %d on the server; afm run with the same project follows it.\n", r.ID)
	}
	return "afm run builds it.\n"
}

// toFollowedRun is r as a start that found it already building answers.
func toFollowedRun(r store.Run) api.Run {
	out := toRun(r)
	out.Following = true
	return out
}
