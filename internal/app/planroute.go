package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// planRoute is where each ticket of a plan is built: in the run asked
// for, in a run on the repo of another kept project, or, when no kept
// project holds the repo it needs, in none. Otherwise two web tickets
// could be planned into a run with only the API repo, whose builder then
// stalls.
type planRoute struct {
	own      []string
	others   []routeGroup
	unplaced []store.Unplaced
}

// routeGroup is the tickets a run on one kept project's repo builds.
type routeGroup struct {
	project api.Project
	repo    string // the repo, owner/name, the tickets need
	keys    []string
}

// split reports whether any ticket is built outside the run asked for.
func (r planRoute) split() bool { return len(r.others) > 0 || len(r.unplaced) > 0 }

// add puts key in the run on project p's repo.
func (r *planRoute) add(p api.Project, repo, key string) {
	i := slices.IndexFunc(r.others, func(g routeGroup) bool { return g.project.Name == p.Name })
	if i < 0 {
		r.others = append(r.others, routeGroup{project: p, repo: repo})
		i = len(r.others) - 1
	}
	r.others[i].keys = append(r.others[i].keys, key)
}

// routeTickets places each ticket plan o would plan by the repo it names:
// its description's Repo: line, else the repo it was drafted for. One
// naming none, or one of the run's repos, stays in the run. A plan with
// no GitHub repo places nothing.
func (b *backend) routeTickets(ctx context.Context, o cli.PlanOptions) (planRoute, error) {
	repos := planRepos(o)
	if len(repos) == 0 || b.cfg.Ready == nil {
		return planRoute{}, nil
	}
	pk, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return planRoute{}, err
	}
	tr, err := b.cfg.Ready(pk.ForRepo(o.GitHubRepo, o.Team))
	if err != nil {
		// The plan opens the tracker too, and says why it cannot, as
		// before routing.
		b.cfg.Log.Debug("place the plan's tickets: open the tracker", "err", err)
		return planRoute{}, nil
	}
	set, err := listToPlan(ctx, b.st, o, tr)
	if err != nil {
		return planRoute{}, err
	}
	tickets := planTickets(set)
	keys := make([]string, len(tickets))
	for i, t := range tickets {
		keys[i] = t.Key
	}
	drafted, err := b.st.TicketRepos(ctx, keys)
	if err != nil {
		return planRoute{}, err //nolint:wrapcheck // the store says what it was reading
	}
	projects, err := b.Projects(ctx)
	if err != nil {
		return planRoute{}, err
	}
	var out planRoute
	for _, t := range tickets {
		// The repo alone: a routing may name files and blockers after it.
		named := cmp.Or(plan.NamedRepo(t.Description), plan.RepoName(drafted[t.Key]))
		if named == "" || plan.HoldsRepo(named, repos) {
			out.own = append(out.own, t.Key)
			continue
		}
		if p, r, ok := keptRepo(projects, named); ok {
			out.add(p, r.GitHubRepo, t.Key)
			continue
		}
		out.unplaced = append(out.unplaced, store.Unplaced{Ticket: t.Key, Repo: named, Epic: o.Project, By: o.By})
	}
	out.own = ownKeys(o, out)
	return out, nil
}

// ownKeys are the keys the run asked for builds: of a plan of picked
// tickets, those picked and not placed elsewhere, so one the tracker
// leaves out is still said to be; of a project's, those routed to it.
func ownKeys(o cli.PlanOptions, r planRoute) []string {
	if len(o.Tickets) == 0 || !r.split() {
		return r.own
	}
	elsewhere := map[string]bool{}
	for _, g := range r.others {
		for _, k := range g.keys {
			elsewhere[k] = true
		}
	}
	for _, u := range r.unplaced {
		elsewhere[u.Ticket] = true
	}
	return slices.DeleteFunc(slices.Clone(o.Tickets), func(k string) bool { return elsewhere[k] })
}

// keptRepo is the first kept project, by name, holding the repo named,
// and that repo.
func keptRepo(projects []api.Project, named string) (api.Project, api.RepoOptions, bool) {
	for _, p := range projects {
		if r, ok := projectRepo(p, named); ok {
			return p, r, true
		}
	}
	return api.Project{}, api.RepoOptions{}, false
}

// planRouted makes one plan per run route places tickets in: the run
// asked for, then one on each other kept project's repo, each on its own
// base, and keeps the tickets no project can build for Home. It says
// which run each ticket went to and how to approve each.
func (b *backend) planRouted(ctx context.Context, o cli.PlanOptions, route planRoute) (api.PlanResult, error) {
	var out strings.Builder
	writeRoute(&out, o, route)
	var errs []error
	if len(route.own) > 0 {
		errs = append(errs, b.planPart(ctx, planOfKeys(o, route.own), "", &out))
	}
	for _, g := range route.others {
		n, err := b.otherRepoPlan(ctx, o, g)
		if err == nil {
			err = b.planPart(ctx, n, g.project.Name, &out)
		}
		errs = append(errs, err)
	}
	if err := b.keepUnplaced(ctx, route.unplaced); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return api.PlanResult{}, fmt.Errorf("%s%w", out.String(), apiErr(err))
	}
	return api.PlanResult{Text: out.String()}, nil
}

// planPart makes plan o, one of a routed plan's runs, and says how to
// approve it.
func (b *backend) planPart(ctx context.Context, o cli.PlanOptions, project string, out *strings.Builder) error {
	fmt.Fprintf(out, "\n== Run on %s%s ==\n", o.GitHubRepo, keptNote(project))
	if err := b.plan(ctx, o, out); err != nil {
		return fmt.Errorf("plan %s in %s: %w", strings.Join(o.Tickets, ", "), o.GitHubRepo, err)
	}
	fmt.Fprintf(out, "Approve it with afm plan --approve --project %q --github-repo %s\n", o.Project, o.GitHubRepo)
	return b.st.ClearUnplaced(ctx, o.Tickets) //nolint:wrapcheck // the store says what it was doing
}

func keptNote(project string) string {
	if project == "" {
		return ""
	}
	return " (kept project " + project + ")"
}

// writeRoute says where each ticket of the plan goes.
func writeRoute(out *strings.Builder, o cli.PlanOptions, route planRoute) {
	n := len(route.others)
	if len(route.own) > 0 {
		n++
	}
	fmt.Fprintf(out, "These tickets are built in %d run(s), one per repo:\n", n)
	if len(route.own) > 0 {
		fmt.Fprintf(out, "  %s in %s\n", strings.Join(route.own, ", "), o.GitHubRepo)
	}
	for _, g := range route.others {
		fmt.Fprintf(out, "  %s in %s%s\n", strings.Join(g.keys, ", "), g.repo, keptNote(g.project.Name))
	}
	for _, u := range route.unplaced {
		fmt.Fprintf(out, "  %s needs %s and is left in %s: %s\n", u.Ticket, u.Repo, cmp.Or(o.ReadyState, "the ready state"), unplacedHow(u.Repo))
	}
}

// unplacedHow says how to have a ticket needing repo built.
func unplacedHow(repo string) string {
	return fmt.Sprintf("no kept project holds %s; add one with afm project add <name> --github-repo %s --repo <its clone>, then plan it again", repo, repo)
}

// keepUnplaced keeps us for Home.
func (b *backend) keepUnplaced(ctx context.Context, us []store.Unplaced) error {
	for _, u := range us {
		if err := b.st.KeepUnplaced(ctx, u); err != nil {
			return err //nolint:wrapcheck // the store says what it was doing
		}
	}
	return nil
}

// planOfKeys is plan o of keys alone, its run's too.
func planOfKeys(o cli.PlanOptions, keys []string) cli.PlanOptions {
	o.Tickets = keys
	if o.Run != nil {
		ro := *o.Run
		ro.Tickets = keys
		o.Run = &ro
	}
	return o
}

// otherRepoPlan is the plan of g's tickets in a run on its kept project's
// repo: the project's repos, base, checks and builders, with o's tracker
// project, team, states, architect and who asked. Approving it starts its
// run, as the project's own plans do.
func (b *backend) otherRepoPlan(ctx context.Context, o cli.PlanOptions, g routeGroup) (cli.PlanOptions, error) {
	n := cli.PlanOptions{ProjectName: g.project.Name, Pack: o.Pack, Mode: cli.PlanMake, Project: o.Project, Team: o.Team,
		ReadyState: o.ReadyState, ReadyStateGiven: o.ReadyStateGiven, InProgressState: o.InProgressState, RunReadyState: o.RunReadyState,
		Store: o.Store, Model: o.Model, TimeCap: o.TimeCap, UsageMax: o.UsageMax, By: o.By, Version: o.Version, PlanAge: o.PlanAge,
		Server: o.Server, Tickets: g.keys, ApproveOnly: o.ApproveOnly}
	n = n.WithProject(g.project)
	n.Run = &api.RunOptions{ProjectName: g.project.Name}
	ro, err := b.planRunOptions(ctx, n)
	if err != nil {
		return cli.PlanOptions{}, fmt.Errorf("plan %s in kept project %s: %w", strings.Join(g.keys, ", "), g.project.Name, err)
	}
	n.Run = &ro
	return n, nil
}
