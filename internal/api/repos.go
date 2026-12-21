package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// RepoOptions is one more repo a run, plan or project holds besides its own
// GitHubRepo: the GitHub repository and the operator's clone of it. Base,
// remote and worktrees left empty are the repo's kept project's, else
// main, origin and a folder beside the run's own worktrees.
type RepoOptions struct {
	GitHubRepo string
	Repo       string
	Base       string `json:",omitempty"`
	Remote     string `json:",omitempty"`
	Worktrees  string `json:",omitempty"`
	// Checks are the repo's own checks, run in its lane in place of the
	// run's; none keeps the run's.
	Checks []string `json:",omitempty"`
	// Project is the kept project the repo's lane takes its options from,
	// as an epic built from each repo's project names it; empty finds a
	// kept project of the repo.
	Project string `json:",omitempty"`
	// Name, Description and Stack say what the repo is called (such as ui,
	// backend or devops), what it holds and what it is built with. The
	// architect routes each ticket by them; its sandbox stack still comes
	// from its project or the pack's recipe.
	Name        string `json:",omitempty"`
	Description string `json:",omitempty"`
	Stack       string `json:",omitempty"`
}

// AllRepos is the run's own repo, with the run's checks, when it names one,
// then its other repos.
func (o RunOptions) AllRepos() []RepoOptions {
	var out []RepoOptions
	if o.GitHubRepo != "" {
		out = append(out, RepoOptions{GitHubRepo: o.GitHubRepo, Repo: o.Repo, Base: o.Base, Remote: o.Remote, Worktrees: o.Worktrees,
			Checks: o.Checks, Name: o.RepoName, Description: o.RepoDescription, Stack: o.RepoStack})
	}
	return append(out, o.OtherRepos...)
}

// ParseRepoSpec reads one --with-repo value:
// owner/name=dir[,base=b][,remote=r][,worktrees=w][,name=n][,stack=s][,check=c]...[,description=d].
// Each check= is one of the repo's own checks, in order; a check cannot
// hold a comma. A description runs to the end of the value, so it may hold
// commas. The folder is left as given, for the caller to make absolute.
func ParseRepoSpec(s string) (RepoOptions, error) {
	return ParseRepoFlag("--with-repo", s)
}

// ParseRepoFlag is ParseRepoSpec for a value of the flag named flag, which
// its errors name.
func ParseRepoFlag(flag, s string) (RepoOptions, error) {
	s = strings.TrimSpace(s)
	bad := func(why string) (RepoOptions, error) {
		return RepoOptions{}, fmt.Errorf("%s %q: %s", flag, s, why)
	}
	spec, desc, described := strings.Cut(s, ",description=")
	parts := strings.Split(spec, ",")
	name, dir, ok := strings.Cut(parts[0], "=")
	if !ok {
		return bad("want owner/name=dir")
	}
	r := RepoOptions{GitHubRepo: strings.TrimSpace(name), Repo: strings.TrimSpace(dir)}
	if !isOwnerName(r.GitHubRepo) {
		return bad("the repo must be owner/name")
	}
	if r.Repo == "" {
		return bad("the clone's folder is missing")
	}
	if r.Description = strings.TrimSpace(desc); described && r.Description == "" {
		return bad("description is empty")
	}
	fields := map[string]*string{"base": &r.Base, "remote": &r.Remote, "worktrees": &r.Worktrees, "name": &r.Name, "stack": &r.Stack}
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			return bad(fmt.Sprintf("%q is not key=value", p))
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		dst, known := fields[k]
		switch {
		case !known && k != "check":
			return bad(fmt.Sprintf("unknown key %q: give base, remote, worktrees, name, stack, check or description", k))
		case v == "":
			return bad(k + " is empty")
		case k == "check":
			r.Checks = append(r.Checks, v)
			continue
		}
		*dst = v
	}
	return r, nil
}

func isOwnerName(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	return ok && owner != "" && name != "" && !strings.ContainsAny(name, "/ ") && !strings.Contains(owner, " ")
}

// checkOtherRepos refuses another repo with no name or folder, one named
// twice, the run's own included, or one with an empty check.
func checkOtherRepos(own string, others []RepoOptions) error {
	seen := map[string]bool{}
	if o := strings.ToLower(strings.TrimSpace(own)); o != "" {
		seen[o] = true
	}
	for i, r := range others {
		name := strings.ToLower(strings.TrimSpace(r.GitHubRepo))
		switch {
		case name == "":
			return fmt.Errorf("repo %d has no GitHub repo", i+1)
		case strings.TrimSpace(r.Repo) == "":
			return fmt.Errorf("repo %s has no folder", r.GitHubRepo)
		case seen[name]:
			return fmt.Errorf("repo %s is named twice", r.GitHubRepo)
		case slices.ContainsFunc(r.Checks, func(c string) bool { return strings.TrimSpace(c) == "" }):
			return fmt.Errorf("repo %s has an empty check", r.GitHubRepo)
		}
		seen[name] = true
	}
	return nil
}

// projectJSON is how a Project is sent: with Repos, its own repo then its
// other repos, worked out on every read.
type projectJSON Project

// MarshalJSON sends the project with its repos.
func (p Project) MarshalJSON() ([]byte, error) {
	p.Repos = p.Options.AllRepos()
	if p.Repos == nil {
		p.Repos = []RepoOptions{}
	}
	b, err := json.Marshal(projectJSON(p))
	if err != nil {
		return nil, fmt.Errorf("encode project %s: %w", p.Name, err)
	}
	return b, nil
}
