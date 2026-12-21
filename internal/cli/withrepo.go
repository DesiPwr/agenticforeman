package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// withRepoUsage is --with-repo's help, the same on afm run, afm start,
// afm plan and afm project add.
const withRepoUsage = "another repo the run holds besides --github-repo, as " +
	"owner/name=dir[,base=b][,remote=r][,worktrees=w][,name=n][,stack=s][,check=c]...[,description=what it holds, to the end]; " +
	"repeat for more. Each check= is a check the repo's tickets must pass in place of the run's. With --use, replaces the project's other repos"

// otherRepos reads the --with-repo values, making their folders absolute,
// since the server may run elsewhere. A repo named twice, own (the run's
// --github-repo, when given) included, is refused.
func otherRepos(values []string, own string) ([]api.RepoOptions, error) {
	if len(values) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	if own != "" {
		seen[strings.ToLower(own)] = true
	}
	out := make([]api.RepoOptions, 0, len(values))
	for _, v := range values {
		r, err := api.ParseRepoSpec(v)
		if err != nil {
			return nil, err //nolint:wrapcheck // the error names the flag and value
		}
		if seen[strings.ToLower(r.GitHubRepo)] {
			return nil, fmt.Errorf("--with-repo %q: repo %s is named twice", v, r.GitHubRepo)
		}
		seen[strings.ToLower(r.GitHubRepo)] = true
		if r.Repo, err = absolute(r.Repo); err != nil {
			return nil, err
		}
		if r.Worktrees, err = absolute(r.Worktrees); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// writeProjects prints one line per project: its name, then each of its
// repos' owner/name and folder.
func writeProjects(w io.Writer, ps []api.Project) error {
	for _, p := range ps {
		fields := []string{p.Name}
		for _, r := range p.Options.AllRepos() {
			fields = append(fields, r.GitHubRepo, r.Repo)
		}
		if len(p.Options.AllRepos()) == 0 {
			fields = append(fields, "", "")
		}
		if err := say(w, "%s\n", strings.Join(fields, "  ")); err != nil {
			return err
		}
	}
	return nil
}

func listProjects(ctx context.Context, c *api.Client, w io.Writer) error {
	ps, err := c.Projects(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	if len(ps) == 0 {
		return say(w, "No projects.\n")
	}
	return writeProjects(w, ps)
}
