package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ErrBaseNotMerged is returned, wrapped, when no file is left in conflict
// but the base branch is still not part of the ticket's branch: the merge
// was never committed, or was aborted.
var ErrBaseNotMerged = errors.New("the base branch is not merged into the branch")

// ErrBranchMoved is returned, wrapped, when the pull request's branch on the
// remote is not where afm's copy of it is: someone pushed to the pull
// request. Merging into afm's copy and pushing would drop their commits.
var ErrBranchMoved = errors.New("the pull request's branch on the remote moved")

// ErrRebased is returned, wrapped, when the branch's commit from before the
// merge is no longer in its history: the merge was replaced by a rebase or a
// reset, which a plain push to the open pull request cannot publish.
var ErrRebased = errors.New("the branch's history was rewritten, not merged")

// Merge is a base merge begun in a ticket's worktree.
type Merge struct {
	Tip       string   // the branch's commit on the remote before afm merged, which must stay in its history
	Base      string   // the base commit merged
	Conflicts []string // files left in conflict, marked, for the builder
	Files     []string // files a clean merge changed on the branch; none if the base was already in it
	Commits   []string // subjects of the base's commits a catch-up brought in, newest first
}

// BaseHead fetches the remote base branch and returns its commit. Conflicts
// and MergeBase work against what was last fetched.
func (m *Manager) BaseHead(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.git(ctx, "fetch", "--quiet", m.cfg.Remote, m.cfg.Base); err != nil {
		return "", fmt.Errorf("sandbox: fetch base: %w", err)
	}
	head, err := m.git(ctx, "rev-parse", "--verify", m.baseRef()+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("sandbox: read base: %w", err)
	}
	return head, nil
}

// Conflicts fetches the pull request's branch and lists the files that would
// conflict if the fetched base were merged into it, or nil if it merges
// cleanly. It reads the branch as it is on the remote, so a push made to the
// pull request directly is seen, and needs no worktree. It changes no
// branch.
func (m *Manager) Conflicts(ctx context.Context, sb Sandbox) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	remote, err := m.fetchBranch(ctx, sb)
	if err != nil {
		return nil, err
	}
	return mergeTree(ctx, sb, m.cfg.Repo, remote, m.baseRef())
}

// mergeTree tries merging theirs into ours in dir's repository with git
// merge-tree, which checks nothing out and moves no branch, and lists the
// files that would conflict, or nil if it merges cleanly.
func mergeTree(ctx context.Context, sb Sandbox, dir, ours, theirs string) ([]string, error) {
	// merge-tree exits 1 when the merge conflicts, printing the tree it
	// would write and then the conflicted files.
	out, code, err := gitStatus(ctx, dir, "merge-tree", "--write-tree", "--name-only", "--no-messages", ours, theirs)
	switch {
	case err != nil:
		return nil, fmt.Errorf("sandbox %s: check for conflicts: %w", sb.Key, err)
	case code == 0:
		return nil, nil
	case code == 1:
		lines := strings.Split(out, "\n")
		return files(strings.Join(lines[1:], "\n")), nil
	}
	return nil, fmt.Errorf("sandbox %s: check for conflicts: git merge-tree exited %d: %s", sb.Key, code, out)
}

// MergeBase merges the fetched base into the ticket's worktree with a merge
// commit, never a rebase, so the branch's history is kept and a plain push
// publishes it. Files in conflict are left in the worktree, marked, for the
// builder to resolve and commit. It first fetches the pull request's branch
// and refuses, with an error wrapping ErrBranchMoved and the worktree left
// as it was, unless the worktree is at the same commit.
func (m *Manager) MergeBase(ctx context.Context, sb Sandbox) (Merge, error) {
	tip, err := run(ctx, sb.Dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the branch: %w", sb.Key, err)
	}
	return m.merge(ctx, sb, tip)
}

// MergeBaseAgain merges the fetched base once more into a worktree that
// holds afm's own unpushed merge of it, for a base that moved again before
// the push. tip is the branch's commit on the remote that the first merge
// started from. It refuses, with an error wrapping ErrBranchMoved, unless
// the remote branch is still at tip, and, wrapping ErrRebased, unless tip is
// still in the worktree's history.
func (m *Manager) MergeBaseAgain(ctx context.Context, sb Sandbox, tip string) (Merge, error) {
	if err := isAncestor(ctx, sb, tip, ErrRebased); err != nil {
		return Merge{}, err
	}
	return m.merge(ctx, sb, tip)
}

// merge merges the fetched base into the worktree once the remote branch is
// confirmed to be at tip, and lists what a clean merge changed.
func (m *Manager) merge(ctx context.Context, sb Sandbox, tip string) (Merge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	remote, err := m.fetchBranch(ctx, sb)
	if err != nil {
		return Merge{}, err
	}
	pushed, err := m.git(ctx, "rev-parse", "--verify", remote+"^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the remote branch: %w", sb.Key, err)
	}
	if tip != pushed {
		return Merge{}, fmt.Errorf("sandbox %s: %w: %s is at %s on the remote, afm's copy started from %s",
			sb.Key, ErrBranchMoved, sb.Branch, pushed, tip)
	}
	base, err := m.git(ctx, "rev-parse", "--verify", m.baseRef()+"^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read base: %w", sb.Key, err)
	}
	return m.mergeIn(ctx, sb, tip, base)
}

// CatchUp fetches the base and merges it into a ticket's worktree before
// its builder starts or resumes on a branch it already had, with a merge
// commit, never a rebase, as MergeBase does. A branch the base is already
// part of, as a new one cut from it is, is left alone and gets an empty
// Merge. Unlike MergeBase it does not compare with the remote branch: a
// ticket restarting may never have pushed it.
func (m *Manager) CatchUp(ctx context.Context, sb Sandbox) (Merge, error) {
	base, err := m.BaseHead(ctx)
	if err != nil {
		return Merge{}, err
	}
	err = isAncestor(ctx, sb, base, ErrBaseNotMerged)
	if err == nil || !errors.Is(err, ErrBaseNotMerged) {
		return Merge{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tip, err := run(ctx, sb.Dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the branch: %w", sb.Key, err)
	}
	subjects, err := run(ctx, sb.Dir, nil, "log", "--format=%s", tip+".."+base)
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: list what the base brings in: %w", sb.Key, err)
	}
	out, err := m.mergeIn(ctx, sb, tip, base)
	out.Commits = files(subjects)
	return out, err
}

// DryMerge is what merging the base into a ticket's branch would do, tried
// without touching the branch.
type DryMerge struct {
	Base      string   // the base commit tried; empty when the branch already has it
	Conflicts []string // files that would conflict; none when the merge is clean
}

// DryCatchUp fetches the base and tries merging it into the ticket's
// worktree with git merge-tree, which checks nothing out and moves no
// branch.
func (m *Manager) DryCatchUp(ctx context.Context, sb Sandbox) (DryMerge, error) {
	base, err := m.BaseHead(ctx)
	if err != nil {
		return DryMerge{}, err
	}
	err = isAncestor(ctx, sb, base, ErrBaseNotMerged)
	if err == nil || !errors.Is(err, ErrBaseNotMerged) {
		return DryMerge{}, err
	}
	conflicts, err := mergeTree(ctx, sb, sb.Dir, "HEAD", base)
	if err != nil {
		return DryMerge{}, err
	}
	return DryMerge{Base: base, Conflicts: conflicts}, nil
}

// mergeIn merges base into the worktree, at tip, and lists what a clean
// merge changed. Files in conflict are left marked for the builder.
func (m *Manager) mergeIn(ctx context.Context, sb Sandbox, tip, base string) (Merge, error) {
	before, err := run(ctx, sb.Dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the branch: %w", sb.Key, err)
	}
	msg := fmt.Sprintf("Merge %s into %s", m.baseRef(), sb.Branch)
	_, mergeErr := run(ctx, sb.Dir, nil, "merge", "--no-ff", "--no-edit", "-m", msg, base)
	conflicts, err := unmerged(ctx, sb)
	if err != nil {
		return Merge{}, err
	}
	if mergeErr != nil && conflicts == nil {
		return Merge{}, fmt.Errorf("sandbox %s: merge base: %w", sb.Key, mergeErr)
	}
	out := Merge{Tip: tip, Base: base, Conflicts: conflicts}
	if conflicts == nil {
		changed, err := run(ctx, sb.Dir, nil, "diff", "--name-only", before, "HEAD")
		if err != nil {
			return Merge{}, fmt.Errorf("sandbox %s: list what the merge changed: %w", sb.Key, err)
		}
		out.Files = files(changed)
	}
	return out, nil
}

// Unresolved lists the files still in conflict in the ticket's worktree. With
// none left, it checks the fetched base is now part of the branch, or returns
// an error wrapping ErrBaseNotMerged, and that tip, the branch's commit from
// before the merge, still is, or returns an error wrapping ErrRebased.
func (m *Manager) Unresolved(ctx context.Context, sb Sandbox, tip string) ([]string, error) {
	left, err := unmerged(ctx, sb)
	if err != nil || left != nil {
		return left, err
	}
	if err := isAncestor(ctx, sb, m.baseRef(), ErrBaseNotMerged); err != nil {
		return nil, err
	}
	return nil, isAncestor(ctx, sb, tip, ErrRebased)
}

// Resolved lists the files a catch-up merge left still in conflict. With
// none left, it checks the base commit it merged is now part of the branch,
// or returns an error wrapping ErrBaseNotMerged, and the branch's commit
// from before it still is, or returns an error wrapping ErrRebased. Unlike
// Unresolved it does not ask for the base as last fetched, which other
// tickets' fetches move on.
func (m *Manager) Resolved(ctx context.Context, sb Sandbox, merge Merge) ([]string, error) {
	left, err := unmerged(ctx, sb)
	if err != nil || left != nil {
		return left, err
	}
	if err := isAncestor(ctx, sb, merge.Base, ErrBaseNotMerged); err != nil {
		return nil, err
	}
	return nil, isAncestor(ctx, sb, merge.Tip, ErrRebased)
}

// isAncestor returns nil if commit is in the history of the worktree's HEAD,
// or an error wrapping missing if not.
func isAncestor(ctx context.Context, sb Sandbox, commit string, missing error) error {
	_, code, err := gitStatus(ctx, sb.Dir, "merge-base", "--is-ancestor", commit, "HEAD")
	switch {
	case err != nil:
		return fmt.Errorf("sandbox %s: check the merge: %w", sb.Key, err)
	case code == 1:
		return fmt.Errorf("sandbox %s: %w", sb.Key, missing)
	case code != 0:
		return fmt.Errorf("sandbox %s: check the merge: git merge-base exited %d", sb.Key, code)
	}
	return nil
}

// fetchBranch fetches the ticket's branch from the remote, as its pull
// request has it, and returns the ref it was fetched to.
func (m *Manager) fetchBranch(ctx context.Context, sb Sandbox) (string, error) {
	ref := "refs/remotes/" + m.cfg.Remote + "/" + sb.Branch
	if _, err := m.git(ctx, "fetch", "--quiet", m.cfg.Remote, "+refs/heads/"+sb.Branch+":"+ref); err != nil {
		return "", fmt.Errorf("sandbox %s: fetch the pull request's branch: %w", sb.Key, err)
	}
	return ref, nil
}

func (m *Manager) baseRef() string { return m.cfg.Remote + "/" + m.cfg.Base }

func unmerged(ctx context.Context, sb Sandbox) ([]string, error) {
	out, err := run(ctx, sb.Dir, nil, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, fmt.Errorf("sandbox %s: list conflicts: %w", sb.Key, err)
	}
	return files(out), nil
}

func files(out string) []string {
	var fs []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			fs = append(fs, l)
		}
	}
	return fs
}

// gitStatus runs git in dir and returns its output and exit code, for the
// commands whose exit code is an answer rather than a failure. err is set
// only when git could not run at all.
func gitStatus(ctx context.Context, dir string, args ...string) (string, int, error) {
	//nolint:gosec // G204: git with afm's own arguments.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return strings.TrimSpace(string(out)), exit.ExitCode(), nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), 0, nil
}
