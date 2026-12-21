package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// rerunTo is how a resumed ticket is built again: the options and plan a
// person approved for its run, changed as the resume asks. ok is false
// when it is not built again at once; why then says so, and is empty when
// its run has not ended, where a resume works as it always has.
type rerunTo struct {
	ok   bool
	why  string
	opts cli.RunOptions
	plan plan.Plan
}

// rerunOf says whether resuming key, held in run r with approved plan p,
// builds it again at once on that plan. Builder patterns other than the
// run's are refused unless the resume confirms them, since they widen what
// builders may run; checks or patterns given to a resume that builds
// nothing at once are refused, as nothing would use them.
func (b *backend) rerunOf(ctx context.Context, r store.Run, key string, p *plan.Plan, o api.ResumeOptions) (rerunTo, error) {
	to, err := b.rerunPlan(ctx, r, key, p, o)
	if err != nil {
		return rerunTo{}, err
	}
	changes := len(o.Checks) > 0 || len(o.BuilderAllow) > 0
	if !to.ok {
		if changes {
			return rerunTo{}, fmt.Errorf("checks and builder patterns change a run of the approved plan, and %s is not built again at once (%s): %w",
				key, cmpWhy(to.why, r), api.ErrInvalid)
		}
		return to, nil
	}
	to.opts.Tickets, to.opts.AutoApprovePlan = []string{key}, false
	if len(o.Checks) > 0 {
		// Given with the resume, so a continue keeps them.
		to.opts.Checks, to.opts.ChecksFilled = o.Checks, false
	}
	if len(o.BuilderAllow) > 0 && !slices.Equal(o.BuilderAllow, to.opts.BuilderAllow) {
		if !o.ConfirmPatterns {
			return rerunTo{}, fmt.Errorf("the builder patterns would change from %s to %s, which widens what builders may run; confirm the patterns to resume %s with them: %w",
				patternList(strings.Join(to.opts.BuilderAllow, "\n")), patternList(strings.Join(o.BuilderAllow, "\n")), key, api.ErrConflict)
		}
		to.opts.BuilderAllow = o.BuilderAllow
	}
	return to, nil
}

func cmpWhy(why string, r store.Run) string {
	if why == "" {
		return fmt.Sprintf("run %d is %s", r.ID, r.State)
	}
	return why
}

// rerunPlan is r's approved plan and run options for key, or why key is
// not built again on them: its run has not ended, the person asked for a
// new plan, the plan does not plan it, afm kept no options to start a run
// with, or its criteria changed since the plan was approved.
func (b *backend) rerunPlan(ctx context.Context, r store.Run, key string, p *plan.Plan, o api.ResumeOptions) (rerunTo, error) {
	switch {
	case r.State != store.RunFinished && r.State != store.RunStopped:
		return rerunTo{}, nil
	case o.Replan:
		return rerunTo{why: o.By + " asked for a new plan"}, nil
	case p == nil:
		return rerunTo{why: fmt.Sprintf("run %d has no approved plan", r.ID)}, nil
	}
	e, ok := p.Ticket(key)
	if !ok {
		return rerunTo{why: fmt.Sprintf("run %d's plan did not plan it", r.ID)}, nil
	}
	opts, found, err := b.runOptionsOf(ctx, r, key)
	if err != nil {
		return rerunTo{}, err
	}
	if !found {
		return rerunTo{why: fmt.Sprintf("afm kept no run options for run %d", r.ID)}, nil
	}
	if why := b.criteriaChanged(ctx, r, e); why != "" {
		return rerunTo{why: why}, nil
	}
	return rerunTo{ok: true, opts: opts, plan: *p}, nil
}

// runOptionsOf are the options run r started with: those kept with its
// plan, else those kept when it started building (its repos, project
// names, pack and builder patterns), else an epic's build options for key,
// each of its repos from its own project. found is false with none.
func (b *backend) runOptionsOf(ctx context.Context, r store.Run, key string) (cli.RunOptions, bool, error) {
	ps, err := b.st.PlanStart(ctx, r.ID)
	if err == nil {
		return keptOptions(r, ps.Options)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return cli.RunOptions{}, false, err //nolint:wrapcheck // store errors say what failed
	}
	rs, err := b.st.RunStart(ctx, r.ID)
	if err == nil {
		return keptOptions(r, rs.Options)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return cli.RunOptions{}, false, err //nolint:wrapcheck // as above
	}
	k, err := b.st.EpicBuild(ctx, r.Epic)
	if errors.Is(err, store.ErrNotFound) {
		return cli.RunOptions{}, false, nil
	}
	if err != nil {
		return cli.RunOptions{}, false, err //nolint:wrapcheck // as above
	}
	o, err := b.epicRunOptions(ctx, r.Epic, keptBuildOptions(k), []string{key})
	if err != nil {
		return cli.RunOptions{}, false, err
	}
	o.BuilderAllow = splitPatterns(r.BuilderAllow)
	return o, true, nil
}

// keptOptions reads run options kept as JSON for run r.
func keptOptions(r store.Run, kept string) (cli.RunOptions, bool, error) {
	var o cli.RunOptions
	if err := json.Unmarshal([]byte(kept), &o); err != nil {
		return cli.RunOptions{}, false, fmt.Errorf("read run %d's options: %w", r.ID, err)
	}
	o.Continue = 0
	return o, true, nil
}

func splitPatterns(kept string) []string {
	if kept == "" {
		return nil
	}
	return strings.Split(kept, "\n")
}

// criteriaChanged says why e's criteria changed since run r's plan was
// approved, empty when they did not. A plan from before afm kept a sum of
// them is taken as unchanged; a tracker that cannot be read is a change,
// since afm cannot tell.
func (b *backend) criteriaChanged(ctx context.Context, r store.Run, e plan.Entry) string {
	if e.Criteria == "" {
		return ""
	}
	tr, err := b.cfg.Tracker()
	if err != nil {
		return fmt.Sprintf("afm could not read its criteria: %v", err)
	}
	t, err := tr.Get(ctx, e.Key)
	if err != nil {
		return fmt.Sprintf("afm could not read its criteria: %v", err)
	}
	if plan.CriteriaSum(t.Description) != e.Criteria {
		return fmt.Sprintf("its criteria changed since run %d's plan was approved", r.ID)
	}
	return ""
}

// rerun records a new run of from's approved plan for key alone, approved
// for the person's resume, and starts it with to's options. A run that
// cannot start is left stopped, so afm run never builds it unasked. One
// that starts holds key from then on: from records key as moved to it, so
// from's status and end name the new run rather than calling key resumed
// there.
func (b *backend) rerun(ctx context.Context, from store.Run, key string, to rerunTo, by string) (int64, error) {
	b.approveMu.Lock()
	defer b.approveMu.Unlock()
	nr, err := b.st.CreateRun(ctx, store.Run{Epic: from.Epic, StartedBy: by, State: store.RunPlanned, Version: b.cfg.Version, Repo: from.Repo,
		BuilderAllow: strings.Join(to.opts.BuilderAllow, "\n")})
	if err != nil {
		return 0, err //nolint:wrapcheck // store errors say what failed
	}
	if err := b.startRerun(ctx, nr, from, key, to, by); err != nil {
		return 0, errors.Join(err, b.st.SetRunState(context.WithoutCancel(ctx), nr.ID, store.RunStopped))
	}
	if err := b.st.MoveTicket(context.WithoutCancel(ctx), from.ID, key, scheduler.StateMoved, nr.ID); err != nil {
		// The new run builds it either way; only from's view of it is stale.
		b.cfg.Log.Error("record a resumed ticket as moved to its new run", "ticket", key, "run", from.ID, "to", nr.ID, "err", err)
	}
	return nr.ID, nil
}

func (b *backend) startRerun(ctx context.Context, nr, from store.Run, key string, to rerunTo, by string) error {
	// The same plan, so the ticket's one retry is not given back.
	if err := b.st.SetRunPlanFrom(ctx, nr.ID, from.ID); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if _, err := plan.Rerun(ctx, b.st, nr.ID, to.plan, key); err != nil {
		return err //nolint:wrapcheck // plan errors say what failed
	}
	body, err := json.Marshal(to.opts)
	if err != nil {
		return fmt.Errorf("encode run %d's options: %w", nr.ID, err)
	}
	ps := store.PlanStart{RunID: nr.ID, Options: string(body)}
	if err := b.st.SetPlanStart(ctx, ps); err != nil {
		return err //nolint:wrapcheck // as above
	}
	approver := fmt.Sprintf("%s (resumed %s on run %d's approved plan)", by, key, from.ID)
	if err := b.st.ApprovePlan(ctx, nr.ID, approver); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return b.startPlanned(ctx, nr, ps)
}
