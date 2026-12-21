package app

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// checkTicketRepos refuses a picked-ticket run holding a ticket an intake
// drafted for a repo the run's project does not have, so a ticket is never
// built in another repo. A ticket no intake drafted is left to the run.
func (b *backend) checkTicketRepos(ctx context.Context, o api.RunOptions) error {
	if len(o.Tickets) == 0 {
		return nil
	}
	repos, err := b.st.TicketRepos(ctx, o.Tickets)
	if err != nil {
		return err
	}
	var wrong []string
	for _, k := range o.Tickets {
		if repo, ok := repos[k]; ok && !repoMatches(o, repo) {
			wrong = append(wrong, fmt.Sprintf("%s was drafted for %s", k, repo))
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("not this run's repo (%s): %s; plan them from a project of their repo: %w",
			o.GitHubRepo, strings.Join(wrong, ", "), api.ErrInvalid)
	}
	return nil
}

// repoMatches reports whether a draft's repo names the run's project: its
// name, or the GitHub repo or folder of any of its repos, in full or by the
// last part.
// The web UI's matchesRepo keeps the same rule, so the two agree.
func repoMatches(o api.RunOptions, repo string) bool {
	r := normRepo(repo)
	if r == "" {
		return false
	}
	var names []string
	all := []string{o.ProjectName, o.GitHubRepo, o.Repo}
	for _, other := range o.OtherRepos {
		all = append(all, other.GitHubRepo, other.Repo)
	}
	for _, n := range all {
		if n = normRepo(n); n != "" {
			names = append(names, n, path.Base(n))
		}
	}
	return slices.Contains(names, r)
}

func normRepo(s string) string { return strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "/") }
