package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// Fail keeps a failed ticket's worktree as it is and records a recovery ref,
// refs/afm/recovery/<key>/<unix time>, holding everything in the worktree,
// committed or not. Untracked files are included; ignored files are not. The
// worktree's own index and files are not changed. A stack is removed with
// its volumes: a held ticket may wait for days, and its volumes could keep
// tens of GB all that time.
func (m *Manager) Fail(ctx context.Context, sb Sandbox) (string, error) {
	ref, err := m.recoveryRef(ctx, sb)
	if err != nil {
		return "", err
	}
	return ref, m.removeStack(ctx, sb)
}

func (m *Manager) recoveryRef(ctx context.Context, sb Sandbox) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	commit, err := snapshot(ctx, sb)
	if err != nil {
		return "", fmt.Errorf("sandbox %s: recovery snapshot: %w", sb.Key, err)
	}
	ref := fmt.Sprintf("%s%s/%d", recoveryPrefix, strings.ToLower(sb.Key), m.now().Unix())
	if _, err := m.git(ctx, "update-ref", ref, commit); err != nil {
		return "", fmt.Errorf("sandbox %s: recovery ref: %w", sb.Key, err)
	}
	return ref, nil
}

const recoveryPrefix = "refs/afm/recovery/"

// Changed summarises what a recovery ref changed since it left the remote
// base, as git diff --stat prints it, for whoever decides what to do with a
// stalled ticket.
func (m *Manager) Changed(ctx context.Context, sb Sandbox, ref string) (string, error) {
	out, err := m.git(ctx, "diff", "--stat", m.baseRef()+"..."+ref)
	if err != nil {
		return "", fmt.Errorf("sandbox %s: what %s changed: %w", sb.Key, ref, err)
	}
	return out, nil
}

// snapshot commits the whole worktree through a throwaway index, so the
// worktree's real index is untouched. A clean worktree gives HEAD itself.
func snapshot(ctx context.Context, sb Sandbox) (string, error) {
	head, err := run(ctx, sb.Dir, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "afm-index-")
	if err != nil {
		return "", fmt.Errorf("temp index: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}

	if _, err := run(ctx, sb.Dir, index, "read-tree", "HEAD"); err != nil {
		return "", err
	}
	if _, err := run(ctx, sb.Dir, index, "add", "--all"); err != nil {
		return "", err
	}
	tree, err := run(ctx, sb.Dir, index, "write-tree")
	if err != nil {
		return "", err
	}
	headTree, err := run(ctx, sb.Dir, nil, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	if tree == headTree {
		return head, nil
	}
	// Signed as afm, so it works without the operator's git identity and is
	// easy to tell apart from real work.
	afm := []string{
		"GIT_AUTHOR_NAME=afm", "GIT_AUTHOR_EMAIL=afm@localhost",
		"GIT_COMMITTER_NAME=afm", "GIT_COMMITTER_EMAIL=afm@localhost",
	}
	return run(ctx, sb.Dir, afm, "commit-tree", tree, "-p", head, "-m", "afm recovery: "+sb.Key)
}

// Merged retires a ticket whose pull request has merged. Its local branch is
// always deleted: the work is on the base branch now, and GitHub often deletes
// the remote branch on merge, so checking the remote would wrongly keep it.
// The ticket leaves the run, so its review gate's notes go too.
func (m *Manager) Merged(ctx context.Context, sb Sandbox) error {
	if err := m.reclaim(ctx, sb); err != nil {
		return err
	}
	if err := gatenotes.Remove(ctx, m.cfg.Repo, sb.Key); err != nil {
		return fmt.Errorf("sandbox %s: %w", sb.Key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteBranch(ctx, sb)
}

// Ready tears down a ticket whose pull request is open: its stack goes with
// its volumes, and its worktree goes. The branch stays, since it is on
// GitHub and Merged deletes it later.
func (m *Manager) Ready(ctx context.Context, sb Sandbox) error {
	return m.reclaim(ctx, sb)
}

// reclaim removes the stack, then the worktree, keeping branch and refs.
func (m *Manager) reclaim(ctx context.Context, sb Sandbox) error {
	if err := m.removeStack(ctx, sb); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeWorktree(ctx, sb)
}

func (m *Manager) removeWorktree(ctx context.Context, sb Sandbox) error {
	// A folder someone already deleted cannot be removed, and git may have
	// forgotten it; pruning drops any stale record so the branch is free to
	// delete.
	if _, err := os.Stat(sb.Dir); errors.Is(err, fs.ErrNotExist) {
		if _, err := m.git(ctx, "worktree", "prune"); err != nil {
			return fmt.Errorf("sandbox %s: prune worktrees: %w", sb.Key, err)
		}
		return nil
	}
	if _, err := m.git(ctx, "worktree", "remove", "--force", sb.Dir); err != nil {
		return fmt.Errorf("sandbox %s: remove worktree: %w", sb.Key, err)
	}
	return nil
}

func (m *Manager) deleteBranch(ctx context.Context, sb Sandbox) error {
	if _, err := m.git(ctx, "branch", "-D", sb.Branch); err != nil {
		return fmt.Errorf("sandbox %s: delete branch: %w", sb.Key, err)
	}
	return nil
}
