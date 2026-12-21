package sandbox

import (
	"context"
	"errors"
	"fmt"
)

// PullBranch fetches the pull request's branch and merges it into the
// ticket's worktree when the remote has commits the worktree lacks, as when
// afm had GitHub merge the base into the open pull request while the ticket
// was held. Without them a resumed builder's push is refused as not a
// fast-forward, and the builder may not fetch or merge to fix it.
// It fast-forwards when the worktree has nothing of its own, and otherwise
// makes a merge commit, never a rebase. Files in conflict are left marked
// for the builder. A worktree that already has the remote's commits is left
// alone and gets an empty Merge, as is one whose branch is not on the
// remote, never pushed. The returned Merge's Base is the remote branch's
// commit, which Resolved then checks is part of the branch.
func (m *Manager) PullBranch(ctx context.Context, sb Sandbox) (Merge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// ls-remote exits 2 when the remote has no such branch.
	heads, code, err := gitStatus(ctx, m.cfg.Repo, "ls-remote", "--exit-code", "--heads", m.cfg.Remote, "refs/heads/"+sb.Branch)
	switch {
	case err != nil:
		return Merge{}, fmt.Errorf("sandbox %s: look for the pull request's branch: %w", sb.Key, err)
	case code == 2:
		return Merge{}, nil
	case code != 0:
		return Merge{}, fmt.Errorf("sandbox %s: look for the pull request's branch: git ls-remote exited %d: %s", sb.Key, code, heads)
	}
	ref, err := m.fetchBranch(ctx, sb)
	if err != nil {
		return Merge{}, err
	}
	remote, err := m.git(ctx, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the remote branch: %w", sb.Key, err)
	}
	err = isAncestor(ctx, sb, remote, ErrBranchMoved)
	if err == nil || !errors.Is(err, ErrBranchMoved) {
		return Merge{}, err
	}
	tip, err := run(ctx, sb.Dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: read the branch: %w", sb.Key, err)
	}
	subjects, err := run(ctx, sb.Dir, nil, "log", "--format=%s", tip+".."+remote)
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: list what the remote branch brings in: %w", sb.Key, err)
	}
	msg := fmt.Sprintf("Merge %s/%s into %s", m.cfg.Remote, sb.Branch, sb.Branch)
	_, mergeErr := run(ctx, sb.Dir, nil, "merge", "--ff", "--no-edit", "-m", msg, remote)
	out, err := merged(ctx, sb, tip, remote, mergeErr)
	out.Commits = files(subjects)
	return out, err
}

// merged reads what a merge of theirs into the worktree, begun at tip, did:
// the files left in conflict, or those a clean merge changed. mergeErr is
// the merge's own error, which only conflicts excuse.
func merged(ctx context.Context, sb Sandbox, tip, theirs string, mergeErr error) (Merge, error) {
	conflicts, err := unmerged(ctx, sb)
	if err != nil {
		return Merge{}, err
	}
	if mergeErr != nil && conflicts == nil {
		return Merge{}, fmt.Errorf("sandbox %s: merge %s: %w", sb.Key, theirs, mergeErr)
	}
	out := Merge{Tip: tip, Base: theirs, Conflicts: conflicts}
	if conflicts != nil {
		return out, nil
	}
	changed, err := run(ctx, sb.Dir, nil, "diff", "--name-only", tip, "HEAD")
	if err != nil {
		return Merge{}, fmt.Errorf("sandbox %s: list what the merge changed: %w", sb.Key, err)
	}
	out.Files = files(changed)
	return out, nil
}
