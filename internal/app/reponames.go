package app

import (
	"context"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// spellRepos asks GitHub how the run's repo and each lane's are spelt,
// keeps that spelling in the store, which rewrites every row naming the
// repo in another case, and returns the options with it. A run can hold
// a repo as its pack typed it, in lowercase, while its tickets name it
// as GitHub does, and then apply none of their answers. A repo GitHub
// cannot be asked about, or answers under another name, as for one
// renamed, keeps the name it was given: the run still builds.
func spellRepos(ctx context.Context, st *store.Store, gh *github.Pool, o cli.RunOptions, lanes []cli.RunOptions,
	log *slog.Logger) (cli.RunOptions, []cli.RunOptions) {
	o.GitHubRepo = spellRepo(ctx, st, gh, o.GitHubRepo, log)
	out := make([]cli.RunOptions, len(lanes))
	for i, l := range lanes {
		l.GitHubRepo = spellRepo(ctx, st, gh, l.GitHubRepo, log)
		out[i] = l
	}
	return o, out
}

func spellRepo(ctx context.Context, st *store.Store, gh *github.Pool, repo string, log *slog.Logger) string {
	if repo == "" || gh == nil {
		return repo
	}
	c, err := gh.Client(repo)
	if err != nil {
		log.Warn("ask GitHub how a repo is spelt; keeping the name given", "repo", repo, "err", err)
		return repo
	}
	name, err := c.FullName(ctx)
	if err != nil {
		log.Warn("ask GitHub how a repo is spelt; keeping the name given", "repo", repo, "err", err)
		return repo
	}
	if !strings.EqualFold(name, repo) {
		log.Warn("GitHub names the repo otherwise, as for one renamed; keeping the name given", "repo", repo, "github", name)
		return repo
	}
	if err := st.SetRepoName(ctx, name); err != nil {
		log.Warn("keep GitHub's spelling of a repo; keeping the name given", "repo", repo, "err", err)
		return repo
	}
	return name
}
