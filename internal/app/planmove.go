package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// MovePlanTicket builds a ticket of a waiting plan in another of the run's
// repos, as by set it: the architect classifies it again there, reading the
// ticket as the tracker has it, and the plan is derived again. The plan
// still waits for approval.
func (b *backend) MovePlanTicket(ctx context.Context, ref api.RunRef, key, repo, by string) (api.PlanView, error) {
	r, err := b.waitingRun(ctx, ref)
	if err != nil {
		return api.PlanView{}, err
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if err != nil {
		return api.PlanView{}, apiErr(err)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return api.PlanView{}, fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	if !slices.ContainsFunc(p.Repos, func(pr plan.Repo) bool { return pr.GitHubRepo == repo }) {
		return api.PlanView{}, fmt.Errorf("run %d's plan cannot build %s in %s: its repos are %v: %w", r.ID, key, repo, planRepoNames(p), api.ErrInvalid)
	}
	t, err := b.movedTicket(ctx, p, key, repo, by)
	if err != nil {
		return api.PlanView{}, err
	}
	pl, err := b.mover(r, p, by)
	if err != nil {
		return api.PlanView{}, err
	}
	// The repo and ticket were checked above, so a failure here is the
	// architect's or the store's, not the request's.
	if _, err := pl.Move(ctx, p, t, by); err != nil {
		return api.PlanView{}, err //nolint:wrapcheck // plan errors say which step failed
	}
	return b.RunPlan(ctx, api.RunRef(r.ID))
}

// movedTicket is the plan's ticket key, as the tracker has it now, to be
// built in repo as by set it.
func (b *backend) movedTicket(ctx context.Context, p plan.Plan, key, repo, by string) (plan.Ticket, error) {
	e, planned := p.Ticket(key)
	if _, held := p.Held(key); !planned && !held {
		return plan.Ticket{}, fmt.Errorf("the plan has no ticket %s: %w", key, api.ErrNotFound)
	}
	tr, err := b.cfg.Tracker()
	if err != nil {
		return plan.Ticket{}, fmt.Errorf("open the tracker: %w", err)
	}
	got, err := tr.Get(ctx, key)
	if err != nil {
		return plan.Ticket{}, fmt.Errorf("read %s from the tracker: %w", key, err)
	}
	return plan.Ticket{Key: key, Title: got.Title, Project: e.Project, Description: got.Description, DependsOn: e.DependsOn,
		Repo: repo, RepoWhy: "set by " + by}, nil
}

// mover is a planner for run r's plan p, over the repos and clones the plan
// recorded, whose architect's turns are recorded against r.
func (b *backend) mover(r store.Run, p plan.Plan, owner string) (*plan.Planner, error) {
	rt, err := b.architect()
	if err != nil {
		return nil, err
	}
	own, others := p.Repos[0], p.Repos[1:]
	addDirs := make([]string, len(others))
	for i, o := range others {
		addDirs[i] = o.Dir
	}
	arch, err := plan.NewArchitect(runtime.NewMetered(rt, b.st, r.ID, nil), b.st,
		plan.ArchitectConfig{RunID: r.ID, Dir: own.Dir, AddDirs: addDirs, Args: architectArgs(), Owner: owner})
	if err != nil {
		return nil, err //nolint:wrapcheck // configuration errors read on their own
	}
	names := namesFrom(b.cfg.Pack, os.Getenv, b.cfg.StorePath)
	return plan.NewPlanner(arch, b.st, plan.PlannerConfig{RunID: r.ID, Epic: r.Epic, Repo: own.Dir, GitHubRepo: own.GitHubRepo, //nolint:wrapcheck // as above
		OtherRepos: others, Project: own.Project, Base: p.Base, Home: names.home, Pack: names.pack, Picked: p.Picked, LeftOut: p.LeftOut,
		References: names.refs, ReferenceRoot: names.refRoot, Name: own.Name, Description: own.Description, Stack: own.Stack,
		SharedAppend: names.sharedAppend, NoPack: p.LocalOnlyProject != ""})
}

func (b *backend) architect() (plan.Runner, error) {
	if b.cfg.Architect != nil {
		return b.cfg.Architect()
	}
	rt, err := claudecli.New(architectConfig(b.cfg.Pack))
	if err != nil {
		return nil, err //nolint:wrapcheck // configuration errors read on their own
	}
	return rt, nil
}

// architectConfig is the runner of the architect's turns outside a run,
// such as moving a plan's ticket or diagnosing a red base: like intake's,
// they read a repo and its requirements, so they take its time cap and
// usage threshold. The runner refuses to start without a cap.
func architectConfig(p pack.Pack) claudecli.Config {
	return runnerConfig("", intakeTimeCap, intakeUsageMax, p)
}

// applyRepoAnswers applies every answered question asking a ticket's repo
// to its run's plan while that plan waits, as the answer reaches afm from
// the tracker after the sweep reads it.
func (b *backend) applyRepoAnswers(ctx context.Context) error {
	planned, err := b.st.ListRuns(ctx, store.RunPlanned)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	var errs []error
	for _, r := range planned {
		ds, err := b.st.RepoUnappliedPersonDecisions(ctx, r.ID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		for _, d := range ds {
			if d.RunID == r.ID {
				errs = append(errs, b.applyRepoAnswer(ctx, d))
			}
		}
	}
	return errors.Join(errs...)
}

// applyRepoAnswer builds the ticket question d asks the repo of in the
// repo a person picked, when d is answered and its run's plan still waits:
// the ticket is moved there, which closes the question. Any other decision,
// or a plan that waits no more, is left as it is.
func (b *backend) applyRepoAnswer(ctx context.Context, d store.PersonDecision) error {
	key, ok := plan.RepoQuestionTicket(d)
	if !ok || d.State != store.PersonDecisionAnswered || !d.AppliedAt.IsZero() || d.Answer < 1 || d.Answer > len(d.Options) {
		return nil
	}
	if _, err := b.waitingRun(ctx, api.RunRef(d.RunID)); errors.Is(err, api.ErrConflict) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := b.MovePlanTicket(ctx, api.RunRef(d.RunID), key, d.Options[d.Answer-1], d.AnsweredBy); err != nil {
		return fmt.Errorf("apply decision %d to run %d's plan: %w", d.ID, d.RunID, err)
	}
	return nil
}

func planRepoNames(p plan.Plan) []string {
	out := make([]string, len(p.Repos))
	for i, r := range p.Repos {
		out[i] = r.GitHubRepo
	}
	return out
}
