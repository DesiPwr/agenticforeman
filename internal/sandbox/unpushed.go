package sandbox

import (
	"context"
	"fmt"
)

// Unpushed are the subjects of the commits in key's worktree that the
// remote's branch lacks, newest first: the work a ticket would leave
// behind if it moved to another machine. branch is the remote
// branch to compare with, the worktree's own when empty. A ticket with no
// worktree here has none; a branch the remote lacks leaves every commit
// past the base unpushed.
func (m *Manager) Unpushed(ctx context.Context, key, branch string) ([]string, error) {
	if !keyPattern.MatchString(key) {
		return nil, fmt.Errorf("sandbox: %q is not a ticket key", key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := m.dir(key)
	got, ok, err := m.registered(ctx, dir)
	if err != nil || !ok {
		return nil, err
	}
	if branch == "" {
		branch = got
	}
	since, err := m.pushedRef(ctx, key, branch)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, dir, nil, "log", "--format=%s", since+"..HEAD")
	if err != nil {
		return nil, fmt.Errorf("sandbox %s: list the commits not pushed: %w", key, err)
	}
	return files(out), nil
}

// pushedRef is what key's worktree is compared with: the remote's branch,
// fetched now, or the base when the remote has no such branch.
func (m *Manager) pushedRef(ctx context.Context, key, branch string) (string, error) {
	// ls-remote exits 2 when the remote has no such branch.
	out, code, err := gitStatus(ctx, m.cfg.Repo, "ls-remote", "--exit-code", "--heads", m.cfg.Remote, "refs/heads/"+branch)
	switch {
	case err != nil:
		return "", fmt.Errorf("sandbox %s: look for its branch on the remote: %w", key, err)
	case code == 2:
		if _, err := m.git(ctx, "fetch", "--quiet", m.cfg.Remote, m.cfg.Base); err != nil {
			return "", fmt.Errorf("sandbox %s: fetch base: %w", key, err)
		}
		return m.baseRef(), nil
	case code != 0:
		return "", fmt.Errorf("sandbox %s: look for its branch on the remote: git ls-remote exited %d: %s", key, code, out)
	}
	return m.fetchBranch(ctx, Sandbox{Key: key, Branch: branch})
}
