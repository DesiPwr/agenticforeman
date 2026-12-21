package app

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ scheduler.Rerouter = runReadier{}

// Reroute builds key, which run r.run found belongs in repo and took out,
// on that repo. See backend.reroute.
func (r runReadier) Reroute(ctx context.Context, key, repo string) (string, error) {
	return r.b.reroute(ctx, r.run, key, repo)
}

// reroute builds key, taken out of run from as it belongs in repo, with
// no person asked: it joins a run already building that repo's kept
// project, else a plan of it is made there and its run started, approved
// by afm as the ticket's own plan was approved by a person. With no kept
// project holding repo it stays in the tracker's ready state, and Home
// names it. It says what it did.
func (b *backend) reroute(ctx context.Context, from int64, key, repo string) (string, error) {
	run, err := b.st.GetRun(ctx, from)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what it was reading
	}
	projects, err := b.Projects(ctx)
	if err != nil {
		return "", err
	}
	p, rp, ok := keptRepo(projects, repo)
	if !ok {
		if err := b.st.KeepUnplaced(ctx, store.Unplaced{Ticket: key, Repo: repo, Epic: run.Epic, By: "afm"}); err != nil {
			return "", err //nolint:wrapcheck // as above
		}
		return "afm left it in the tracker's ready state, and Home names it: " + unplacedHow(repo), nil
	}
	live, ok, err := b.liveRunOn(ctx, rp.GitHubRepo)
	if err != nil {
		return "", err
	}
	if ok {
		if _, err := b.st.AppendEvent(ctx, store.Event{RunID: live.ID, Kind: scheduler.EventTicketAdded, Subject: key, Body: "afm"}); err != nil {
			return "", err //nolint:wrapcheck // as above
		}
		return fmt.Sprintf("afm added it to run %d, which builds %s (kept project %s)", live.ID, rp.GitHubRepo, p.Name), nil
	}
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		if err := b.planElsewhere(context.WithoutCancel(ctx), run, p, rp.GitHubRepo, key); err != nil {
			b.cfg.Log.Warn("plan a rerouted ticket on its repo; it waits in the tracker's ready state", "ticket", key, "repo", repo, "err", err)
		}
	}()
	return fmt.Sprintf("afm is planning it in a new run on %s (kept project %s), started once planned", rp.GitHubRepo, p.Name), nil
}

// runRepoNames are the repos run o holds, owner/name.
func runRepoNames(o cli.RunOptions) []string {
	var out []string
	for _, r := range o.AllRepos() {
		if r.GitHubRepo != "" {
			out = append(out, r.GitHubRepo)
		}
	}
	return out
}

// liveRunOn is a run this server is building whose own repo is repo.
func (b *backend) liveRunOn(ctx context.Context, repo string) (store.Run, bool, error) {
	b.mu.Lock()
	ids := make([]int64, 0, len(b.active))
	for id := range b.active {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		r, err := b.st.GetRun(ctx, id)
		if err != nil {
			return store.Run{}, false, err //nolint:wrapcheck // the store says what it was reading
		}
		if r.State == store.RunRunning && strings.EqualFold(r.Repo, repo) {
			return r, true, nil
		}
	}
	return store.Run{}, false, nil
}

// planElsewhere plans key in a run on kept project p's repo, approves the
// plan as afm and starts its run.
func (b *backend) planElsewhere(ctx context.Context, from store.Run, p api.Project, repo, key string) error {
	pk, err := b.packOf(ctx, p.Pack)
	if err != nil {
		return err
	}
	o := withPlanStates(cli.PlanOptions{Mode: cli.PlanMake, Project: from.Epic, Store: b.cfg.StorePath, Version: b.cfg.Version, By: "afm",
		PlanAge: b.planAge()}.WithDefaults(), pk)
	n, err := b.otherRepoPlan(ctx, o, routeGroup{project: p, repo: repo, keys: []string{key}})
	if err != nil {
		return err
	}
	if err := b.plan(ctx, n, io.Discard); err != nil {
		return fmt.Errorf("plan %s in %s: %w", key, n.GitHubRepo, err)
	}
	r, err := b.st.LatestPlannedRun(ctx, n.Project, n.GitHubRepo)
	if err != nil {
		return fmt.Errorf("find the plan of %s in %s: %w", key, n.GitHubRepo, err)
	}
	by := fmt.Sprintf("afm (rerouted from run %d, whose plan %s approved)", from.ID, from.StartedBy)
	if err := b.st.ApprovePlan(ctx, r.ID, by); err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	_, err = b.startApproved(ctx, r)
	return err
}
