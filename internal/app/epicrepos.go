package app

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// eachRepoRunOptions are the options of a run of an epic's tickets when no
// one kept project holds every repo: the first repo's project gives the
// run's own options, each other repo its project's folder, base, checks
// and, through its lane, one-test command, and the builder patterns of
// every project are added together. The builders and usage limits are
// opts'. A project that does not hold its repo is refused, naming both.
func (b *backend) eachRepoRunOptions(ctx context.Context, epic string, opts api.EpicBuildOptions, tickets []string) (cli.RunOptions, error) {
	var o api.RunOptions
	var allow []string
	for i, er := range opts.Repos {
		p, err := b.Project(ctx, er.Project)
		if err != nil {
			return cli.RunOptions{}, fmt.Errorf("%w: repo %s's project: %w", api.ErrInvalid, er.Repo, err)
		}
		r, ok := projectRepo(p, er.Repo)
		if !ok {
			return cli.RunOptions{}, fmt.Errorf("%w: project %s does not hold repo %s", api.ErrInvalid, p.Name, er.Repo)
		}
		for _, a := range p.Options.BuilderAllow {
			if !slices.Contains(allow, a) {
				allow = append(allow, a)
			}
		}
		if i == 0 {
			o = ownRepoOptions(epic, opts, tickets, p, r)
			continue
		}
		if !holdsRepo(o, r.GitHubRepo) {
			o.OtherRepos = append(o.OtherRepos, r)
		}
	}
	o.BuilderAllow = allow
	return b.checkedRun(ctx, o)
}

// ownRepoOptions are the run's options from the project p of its own repo
// r, with the epic, tickets, builders and usage limits set over them.
func ownRepoOptions(epic string, opts api.EpicBuildOptions, tickets []string, p api.Project, r api.RepoOptions) api.RunOptions {
	o := api.RunOptions{ProjectName: p.Name, Project: epic, Tickets: tickets,
		Builders: opts.Builders, UsageMax: opts.UsageMax, WeeklyCap: opts.WeeklyCap}
	o = o.WithProject(p, map[string]bool{"ProjectName": true, "Project": true, "Tickets": true,
		"Builders": true, "UsageMax": true, "WeeklyCap": true})
	o.GitHubRepo, o.Repo, o.Base, o.Remote, o.Worktrees, o.OtherRepos = r.GitHubRepo, r.Repo, r.Base, r.Remote, r.Worktrees, nil
	if len(r.Checks) > 0 {
		o.Checks = r.Checks
	}
	return o
}

// holdsRepo reports whether run o holds the GitHub repo already.
func holdsRepo(o api.RunOptions, repo string) bool {
	return slices.ContainsFunc(o.AllRepos(), func(r api.RepoOptions) bool { return strings.EqualFold(r.GitHubRepo, repo) })
}

// projectRepo is the repo of project p a draft's repo names, as
// repoMatches reads it, with the project's checks for its own repo and the
// project named; false when p holds no such repo.
func projectRepo(p api.Project, repo string) (api.RepoOptions, bool) {
	want := normRepo(repo)
	for i, r := range p.Options.AllRepos() {
		names := []string{r.GitHubRepo, r.Repo}
		if i == 0 {
			names = append(names, p.Name)
		}
		for _, n := range names {
			if n = normRepo(n); n != "" && (n == want || path.Base(n) == want) {
				r.Project = p.Name
				return r, true
			}
		}
	}
	return api.RepoOptions{}, false
}
