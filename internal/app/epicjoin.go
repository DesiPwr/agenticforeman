package app

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// runEpic is the epic whose tickets filed after planning join a run of p:
// the run's own, when p is of the epic's tickets rather than some named
// ones; empty otherwise. A plan of no picked tickets is the
// epic's, whenever it was saved.
func runEpic(epic string, p plan.Plan) string {
	if p.TakesEpic || len(p.Picked) == 0 {
		return epic
	}
	return ""
}

// takesEpic reports whether a plan of picked keys holds the whole of the
// project's tickets in the ready state, as the tracker lists them now, and
// plans none outside it: then it is the epic's plan, and its run takes
// tickets filed later. A plan of no picked tickets is the project's anyway.
func takesEpic(ctx context.Context, tr readyLister, o cli.PlanOptions, planned []plan.Ticket) (bool, error) {
	if len(o.Tickets) == 0 {
		return o.Project != "", nil
	}
	if o.Project == "" {
		return false, nil
	}
	set, err := tr.ListReady(ctx, tracker.Query{Team: o.Team, Project: o.Project, State: o.ReadyState})
	if err != nil {
		return false, fmt.Errorf("list %s to see whether the picked tickets are all of it: %w", o.Project, err)
	}
	var keys []string
	for _, t := range set.Ready {
		keys = append(keys, t.Key)
	}
	for _, b := range set.Blocked {
		keys = append(keys, b.Key)
	}
	for _, h := range set.Held {
		keys = append(keys, h.Key)
	}
	for _, k := range keys {
		if !slices.Contains(o.Tickets, k) {
			return false, nil
		}
	}
	for _, t := range planned {
		if !slices.Contains(keys, t.Key) {
			return false, nil
		}
	}
	return true, nil
}

// scopeText is the line afm status gives on which tickets run r takes. A
// run that cannot be continued (stuck) takes no more, so none is offered.
func scopeText(r store.Run, p plan.Plan, stuck bool) string {
	if epic := runEpic(r.Epic, p); epic != "" {
		return fmt.Sprintf("Takes: every ready ticket in %s; tickets filed under %s after planning join it.\n", epic, epic)
	}
	named := fmt.Sprintf("Takes: run %d takes only its named tickets: %s.", r.ID, strings.Join(p.Picked, ", "))
	if stuck {
		return named + "\n"
	}
	return fmt.Sprintf("%s Add another with afm run --continue %d --ticket <KEY>.\n", named, r.ID)
}

// AddRunTickets records each ticket as added to the run by hand, once: a
// running run places it in its plan at its next poll, and a stopped one
// once continued. A run whose plan is not approved yet is refused, as it
// takes tickets by being planned again.
func (b *backend) AddRunTickets(ctx context.Context, ref api.RunRef, o api.AddTicketsOptions) (api.Run, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.Run{}, err
	}
	if r.State == store.RunPlanned {
		return api.Run{}, fmt.Errorf("run %d is planned, not started; plan it again with these tickets (afm plan --ticket): %w", r.ID, api.ErrConflict)
	}
	// A run that ended and cannot be continued would never take them in,
	// so they are refused rather than recorded and lost.
	if r.State != store.RunRunning {
		if ok, _, err := continuable(ctx, b.st, r); err != nil {
			return api.Run{}, err
		} else if !ok {
			return api.Run{}, fmt.Errorf("run %d is %s and cannot be continued, so %s cannot join it; plan a new run with them (afm plan --ticket): %w",
				r.ID, r.State, strings.Join(o.Tickets, ", "), api.ErrConflict)
		}
	}
	if err := b.recordAdded(ctx, r.ID, o); err != nil {
		return api.Run{}, err
	}
	// Marked whether or not it was added just now: --first on a ticket
	// already in the run marks it too.
	if o.First {
		if err := b.recordFirst(ctx, r.ID, scheduler.EventTicketFirst, o.Tickets, o.By); err != nil {
			return api.Run{}, err
		}
	}
	return b.fullRun(ctx, r)
}

// recordAdded records each of o's tickets as added to run runID by hand,
// unless it was already and is not out of the run by a person's hand.
func (b *backend) recordAdded(ctx context.Context, runID int64, o api.AddTicketsOptions) error {
	had, err := b.st.ListKindEvents(ctx, runID, scheduler.EventTicketAdded)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	for _, key := range o.Tickets {
		// A ticket parked by a decision, held with afm hold or dropped is
		// recorded again, however it joined: naming it is what brings it
		// back.
		if slices.ContainsFunc(had, func(e store.Event) bool { return e.Subject == key }) && !b.outByPerson(ctx, runID, key) {
			continue
		}
		if _, err := b.st.AppendEvent(ctx, store.Event{RunID: runID, Kind: scheduler.EventTicketAdded, Subject: key, Body: o.By}); err != nil {
			return err //nolint:wrapcheck // as above
		}
	}
	return nil
}

// outByPerson reports whether key is out of run runID until a person
// brings it back (see scheduler.OutByPerson), or dropped from it: adding
// a dropped ticket again joins it as a new one. A ticket that
// cannot be read is not.
func (b *backend) outByPerson(ctx context.Context, runID int64, key string) bool {
	t, err := b.st.GetTicket(ctx, runID, key)
	return err == nil && (scheduler.OutByPerson(t) || t.State == scheduler.StateDropped)
}

// runJoiner places tickets that join a running run in its approved plan,
// with the run's architect, keeping the plan approved. It is the
// scheduler's Joiner.
type runJoiner struct {
	planner *plan.Planner
	repos   []string
	mu      sync.Mutex
	plan    plan.Plan
	// saved reads the run's saved plan, which the run changes as it
	// builds (a blocker unlinked), so a join starts from it.
	saved func(ctx context.Context) (plan.Plan, error)
}

// joinedGraph records a plan with a ticket joined in it, keeping the
// plan's approval, where a new plan would need approving again.
type joinedGraph struct{ *store.Store }

func (g joinedGraph) SavePlan(ctx context.Context, runID int64, body string) error {
	return g.JoinedPlan(ctx, runID, body) //nolint:wrapcheck // store errors say what failed
}

// newRunJoiner is run r's joiner, on its approved plan, whose architect
// arch places each ticket in the repos of o and the plan.
func newRunJoiner(arch *plan.Architect, st *store.Store, r store.Run, o cli.RunOptions, names planNames, approved plan.Plan) (*runJoiner, error) {
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return nil, fmt.Errorf("find the repo: %w", err)
	}
	var others []plan.Repo
	repos := []string{o.GitHubRepo}
	if len(approved.Repos) > 1 {
		others = approved.Repos[1:]
		for _, r := range others {
			repos = append(repos, r.GitHubRepo)
		}
	}
	if o.GitHubRepo == "" {
		repos = nil
	}
	pl, err := plan.NewPlanner(arch, joinedGraph{st}, plan.PlannerConfig{RunID: r.ID, Epic: r.Epic, Repo: repo, GitHubRepo: o.GitHubRepo,
		OtherRepos: others, Project: o.ProjectName, Base: approved.Base, Home: names.home, Pack: names.pack,
		Name: o.RepoName, Description: o.RepoDescription, Stack: o.RepoStack, SharedAppend: names.sharedAppend,
		// A ticket held on the reference check that is placed again has
		// the check run again.
		References: names.refs, ReferenceRoot: names.refRoot})
	if err != nil {
		return nil, err //nolint:wrapcheck // configuration errors read on their own
	}
	saved := func(ctx context.Context) (plan.Plan, error) {
		sp, err := st.GetPlan(ctx, r.ID)
		if err != nil {
			return plan.Plan{}, err //nolint:wrapcheck // store errors say what failed
		}
		return plan.Load(sp.Body) //nolint:wrapcheck // plan errors say what failed
	}
	return &runJoiner{planner: pl, repos: repos, plan: approved, saved: saved}, nil
}

// joinerOf is the run's joiner, on the run's own architect. One that cannot
// be made is logged, and the run builds its plan with no ticket joining.
func joinerOf(deps scheduler.Deps, st *store.Store, r store.Run, o cli.RunOptions, names planNames, approved plan.Plan) scheduler.Joiner {
	arch, ok := deps.Architect.(*plan.Architect)
	if !ok {
		deps.Log.Warn("the run's architect cannot place tickets that join it; none joins")
		return nil
	}
	j, err := newRunJoiner(arch, st, r, o, names, approved)
	if err != nil {
		deps.Log.Warn("no ticket joins the run", "err", err)
		return nil
	}
	return j
}

// Join places t, with its unfinished blockers dependsOn, in the run's plan,
// after open, the tickets whose pull request is open as it joins. One the
// plan left out at planning stays out: a person left it out, or afm did
// for a reason the plan gives.
func (j *runJoiner) Join(ctx context.Context, t tracker.Ticket, dependsOn, open []string) (scheduler.Joined, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	// The saved plan holds what the run changed since; one that cannot be
	// read leaves the joiner's own copy, as before.
	if p, err := j.saved(ctx); err == nil {
		j.plan = p
	}
	if i := slices.IndexFunc(j.plan.LeftOut, func(h plan.HeldTicket) bool { return h.Key == t.Key }); i >= 0 {
		return scheduler.Joined{}, fmt.Errorf("%s was left out of the plan at planning (%s), so it does not join", t.Key, j.plan.LeftOut[i].Reason)
	}
	pts, err := plan.AssignRepos([]plan.Ticket{{Key: t.Key, Title: t.Title, Project: t.Project, Description: t.Description, DependsOn: dependsOn}}, j.repos)
	if err != nil {
		return scheduler.Joined{}, fmt.Errorf("join %s: %w", t.Key, err)
	}
	pts[0].JoinedAfter = open
	out, err := j.planner.Join(ctx, j.plan, pts[0])
	if err != nil {
		return scheduler.Joined{}, err //nolint:wrapcheck // plan errors name the ticket
	}
	j.plan = out
	e, _ := out.Ticket(t.Key)
	return scheduler.Joined{Plan: out, Repo: e.Repo}, nil
}

// Replan places t again in the run's plan, as Join does, with note in the
// architect's brief: a ticket the plan holds for a person, or one dropped
// from it. Its held entry goes; a person asked for it, so one
// left out at planning is placed too.
func (j *runJoiner) Replan(ctx context.Context, t tracker.Ticket, dependsOn, open []string, note string) (scheduler.Joined, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if p, err := j.saved(ctx); err == nil {
		j.plan = p
	}
	pts, err := plan.AssignRepos([]plan.Ticket{{Key: t.Key, Title: t.Title, Project: t.Project, Description: t.Description, DependsOn: dependsOn}}, j.repos)
	if err != nil {
		return scheduler.Joined{}, fmt.Errorf("place %s again: %w", t.Key, err)
	}
	pts[0].JoinedAfter = open
	out, err := j.planner.Replan(ctx, j.plan, pts[0], note)
	if err != nil {
		return scheduler.Joined{}, err //nolint:wrapcheck // plan errors name the ticket
	}
	j.plan = out
	e, _ := out.Ticket(t.Key)
	return scheduler.Joined{Plan: out, Repo: e.Repo}, nil
}
