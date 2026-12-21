package plan

import (
	"bufio"
	"errors"
	"fmt"
	"strings"
)

// Why a ticket is built in its repo, when it was not the architect's call.
const (
	repoWhyPlan = "its plan names it"
	repoWhyLine = "its Repo: line"
	repoWhyOnly = "the run's only repo"
)

// TicketRepo is the repo ticket key is built in, one of the run's repos
// (owner/name), and why: the plan's ticket's, else the description's
// "Repo:" line (which intake writes into each ticket it creates), else the
// run's only repo. In a run of several repos a ticket naming none is left
// for the architect to place ("", "", nil); one naming a repo the run does
// not hold is refused, naming the ticket. A run with no repos takes what
// the plan says.
func TicketRepo(key, planned, description string, repos []string) (string, string, error) {
	if len(repos) == 0 {
		return planned, "", nil
	}
	named, from, why := planned, "its plan", repoWhyPlan
	if named == "" {
		named, from, why = repoLine(description), "its description", repoWhyLine
	}
	if named != "" {
		if r, ok := matchRepo(named, repos); ok {
			return r, why, nil
		}
	}
	// A one-repo run builds every ticket in its repo, as before runs held
	// several.
	if len(repos) == 1 {
		return repos[0], repoWhyOnly, nil
	}
	if named != "" {
		return "", "", fmt.Errorf("%s: %s names repo %s, which the run does not hold (it holds %s)", key, from, named, strings.Join(repos, ", "))
	}
	return "", "", nil
}

// NamedRepo is the repo a ticket's description names on its "Repo:" line,
// as TicketRepo reads it, or "".
func NamedRepo(description string) string { return repoLine(description) }

// HoldsRepo reports whether repos (owner/name) hold the repo name, as
// TicketRepo matches a ticket's named repo to a run's.
func HoldsRepo(name string, repos []string) bool {
	_, ok := matchRepo(name, repos)
	return ok
}

// repoLine is the value of the first "Repo:" line in a description, or "".
func repoLine(description string) string {
	sc := bufio.NewScanner(strings.NewReader(description))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(line, "Repo:"); ok {
			return RepoName(v)
		}
	}
	return ""
}

// RepoName is the repo a routing text names: its first word, trimmed of the
// quotes, brackets and punctuation around it, or "". A routing may say more
// after the repo, as one may name its files and a blocker, and that text
// is no part of the repo's name.
func RepoName(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], "`'\"()[],;:.*")
}

// matchRepo finds name among repos: the same owner/name, or the same repo
// name alone, case aside, when only one repo has it. name may be a whole
// routing text: an exact repo first, else the repo its first word names.
func matchRepo(name string, repos []string) (string, bool) {
	if r, ok := matchRepoName(name, repos); ok {
		return r, true
	}
	return matchRepoName(RepoName(name), repos)
}

func matchRepoName(name string, repos []string) (string, bool) {
	if name == "" {
		return "", false
	}
	var byName []string
	for _, r := range repos {
		if strings.EqualFold(r, name) {
			return r, true
		}
		if _, short, ok := strings.Cut(r, "/"); ok && strings.EqualFold(short, name) {
			byName = append(byName, r)
		}
	}
	if len(byName) == 1 {
		return byName[0], true
	}
	return "", false
}

// AssignRepos returns tickets with each one's repo, and why, set by
// TicketRepo, or an error naming every ticket that names a repo the run
// does not hold. A ticket naming none in a run of several repos is left
// without one, for the planner to place. tickets is not changed.
func AssignRepos(tickets []Ticket, repos []string) ([]Ticket, error) {
	out := make([]Ticket, len(tickets))
	var errs []error
	for i, t := range tickets {
		repo, why, err := TicketRepo(t.Key, t.Repo, t.Description, repos)
		if err != nil {
			errs = append(errs, err)
		}
		t.Repo = repo
		if t.RepoWhy == "" {
			t.RepoWhy = why
		}
		out[i] = t
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("place tickets in the run's repos: %w", errors.Join(errs...))
	}
	return out, nil
}
