package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrWrongRemote means a clone's remote is not the GitHub repo a run is
// for, so afm would branch from, or push to, another repo's code.
var ErrWrongRemote = errors.New("the clone's remote is not the run's GitHub repo")

// RepoOfURL is the owner/name a git remote URL ends in, in any form git
// takes (scp-like, ssh://, https://, file:// or a path), whatever its host
// or SSH alias; empty when it ends in fewer than two names.
func RepoOfURL(url string) string {
	path := strings.TrimSpace(url)
	if scheme, rest, ok := strings.Cut(path, "://"); ok && !strings.Contains(scheme, "/") {
		// The host, port and user come before the first slash.
		_, path, _ = strings.Cut(rest, "/")
	} else if host, rest, ok := strings.Cut(path, ":"); ok && !strings.Contains(host, "/") {
		path = rest
	}
	path = strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-2] == "" || parts[len(parts)-1] == "" {
		return ""
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

// CheckRemote refuses the clone at dir unless its remote names repo
// (owner/name, any case) for both fetch and push, naming the clone, the
// remote and both repos. When another of its remotes names repo, the error
// says to use it.
func CheckRemote(ctx context.Context, dir, remote, repo string) error {
	urls, err := remoteURLs(ctx, dir)
	if err != nil {
		return err
	}
	got, ok := urls[remote]
	bad := slices.IndexFunc(got, func(u string) bool { return !names(u, repo) })
	if ok && bad < 0 {
		return nil
	}
	what := fmt.Sprintf("%s has no remote %s", dir, remote)
	if ok {
		what = fmt.Sprintf("%s: remote %s is %s (%s)", dir, remote, cmp.Or(RepoOfURL(got[bad]), "no owner/name"), got[bad])
	}
	hint := ""
	for name, us := range urls {
		if name != remote && !slices.ContainsFunc(us, func(u string) bool { return !names(u, repo) }) {
			hint = fmt.Sprintf("; its remote %s is, so give --remote %s", name, name)
			break
		}
	}
	return fmt.Errorf("%s, not the run's GitHub repo %s%s: %w", what, repo, hint, ErrWrongRemote)
}

// names reports whether url is of repo, owner/name in any case.
func names(url, repo string) bool {
	return strings.EqualFold(RepoOfURL(url), strings.TrimSpace(repo))
}

// remoteURLs are the fetch and push URLs of the clone at dir's remotes, by
// name: a remote whose push URL differs is checked for both.
func remoteURLs(ctx context.Context, dir string) (map[string][]string, error) {
	out, err := gitSafe(ctx, dir, "remote", "-v")
	if err != nil {
		return nil, fmt.Errorf("read the remotes of %s: %w", dir, err)
	}
	urls := map[string][]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && !slices.Contains(urls[f[0]], f[1]) {
			urls[f[0]] = append(urls[f[0]], f[1])
		}
	}
	return urls, nil
}
