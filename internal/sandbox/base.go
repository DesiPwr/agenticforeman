package sandbox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrNoBase is a base branch the remote does not have, or a default branch
// that cannot be told.
var ErrNoBase = errors.New("no such base branch")

// ResolveBase returns the base branch of the clone at dir on remote: base
// when given, else the remote's default branch. It checks the branch exists
// on the remote, naming those that do when it does not. The remote itself
// (GitHub) is asked first; one that cannot be reached falls back to what the
// clone last fetched, so a plan offline still knows master from main.
func ResolveBase(ctx context.Context, dir, remote, base string) (string, error) {
	branches, head, err := remoteBranches(ctx, dir, remote)
	if err != nil {
		return "", err
	}
	if base == "" {
		if head == "" {
			return "", fmt.Errorf("cannot tell the default branch of %s in %s; give it with --base: %w", remote, dir, ErrNoBase)
		}
		base = head
	}
	if !slices.Contains(branches, base) {
		return "", fmt.Errorf("no branch %q on %s; its branches are %s: %w", base, remote, branchList(branches), ErrNoBase)
	}
	return base, nil
}

// branchList is branches joined for a message, or "none".
func branchList(branches []string) string {
	if len(branches) == 0 {
		return "none"
	}
	return strings.Join(branches, ", ")
}

// remoteBranches are the branches of remote and its default branch, from
// the remote, else from the clone's remote-tracking refs.
func remoteBranches(ctx context.Context, dir, remote string) ([]string, string, error) {
	out, err := run(ctx, dir, nil, "ls-remote", "--symref", remote, "HEAD", "refs/heads/*")
	if err == nil {
		branches, head := parseLsRemote(out)
		return branches, head, nil
	}
	refs, ferr := run(ctx, dir, nil, "for-each-ref", "--format=%(refname)", "refs/remotes/"+remote+"/")
	if ferr != nil {
		return nil, "", fmt.Errorf("list the branches of %s: %w", remote, errors.Join(err, ferr))
	}
	prefix := "refs/remotes/" + remote + "/"
	var branches []string
	for line := range strings.Lines(refs) {
		if b := strings.TrimPrefix(strings.TrimSpace(line), prefix); b != "" && b != "HEAD" {
			branches = append(branches, b)
		}
	}
	if len(branches) == 0 {
		return nil, "", fmt.Errorf("list the branches of %s: %w", remote, err)
	}
	// No symbolic ref is no default branch known, not an error.
	head, _ := run(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", prefix+"HEAD")
	return branches, strings.TrimPrefix(head, remote+"/"), nil
}

// parseLsRemote reads git ls-remote --symref output: the branches under
// refs/heads and the branch HEAD points at.
func parseLsRemote(out string) ([]string, string) {
	var branches []string
	head := ""
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "ref:" && f[2] == "HEAD" {
			head = strings.TrimPrefix(f[1], "refs/heads/")
			continue
		}
		if len(f) == 2 {
			if b, ok := strings.CutPrefix(f[1], "refs/heads/"); ok {
				branches = append(branches, b)
			}
		}
	}
	return branches, head
}
