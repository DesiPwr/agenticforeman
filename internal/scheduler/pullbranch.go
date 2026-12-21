package scheduler

import (
	"context"
	"errors"
	"fmt"
)

// pullBranch merges the pull request's branch from the remote into the
// ticket's branch before its builder starts or resumes on it, ahead of the
// base's catch-up. afm itself has GitHub merge the base into an
// open pull request whose CI ran on an old base, so the remote branch can
// hold commits a kept worktree lacks; the builder's push is then refused as
// not a fast-forward, and a builder may not fetch or merge to fix it. Any
// branch on the remote is pulled, not only one afm knows has a pull request
// open: afm never force pushes, so the push must carry the remote's commits
// either way. A pull that fails is logged and the build goes on as before.
func (j *job) pullBranch(ctx context.Context) {
	s, bases := j.s, j.lane().Bases
	if bases == nil {
		return
	}
	merge, err := bases.PullBranch(ctx, j.sb)
	if err != nil {
		s.log.Warn("merge the pull request's branch into the branch before its builder resumes", "ticket", j.t.Key, "err", err)
		return
	}
	if merge.Base == "" {
		return
	}
	j.pulled = &merge
	s.log.Info("pull request's branch merged into the branch before its builder resumes", "ticket", j.t.Key,
		"remote", merge.Base, "conflicts", merge.Conflicts)
}

// pullConflicts says whether the pull left files in conflict.
func (j *job) pullConflicts() bool {
	return j.pulled != nil && len(j.pulled.Conflicts) > 0
}

// pullNote tells the builder what afm brought in from the pull request's
// branch on the remote, or what conflicts it is to resolve first.
func (j *job) pullNote() string {
	m := j.pulled
	if m == nil {
		return ""
	}
	if len(m.Conflicts) > 0 {
		return fmt.Sprintf("\nThe pull request's branch on the remote had commits this branch lacked, so afm merged it in: %s. "+
			"The merge conflicts in: %s. First resolve the conflicts so both sides' intent is kept and commit the merge. "+
			"Keep it a merge commit: never rebase, reset or force push. Then carry on with the ticket.\n",
			orNone(m.Commits), list(m.Conflicts))
	}
	return fmt.Sprintf("\nThe pull request's branch on the remote had commits this branch lacked, so afm brought them in "+
		"before you began: %s. Files they changed: %s. A plain push now goes through; never rebase, reset or force push.\n",
		orNone(m.Commits), orNone(m.Files))
}

// checkPulled checks, after the builder's turns, that the pull request's
// branch merged in is committed with nothing left in conflict and was not
// replaced by a rebase.
func (j *job) checkPulled(ctx context.Context) error {
	m := j.pulled
	if m == nil {
		return nil
	}
	left, err := j.lane().Bases.Resolved(ctx, j.sb, *m)
	if err == nil && len(left) > 0 {
		err = errors.New("files are still in conflict")
	}
	if err == nil {
		return nil
	}
	files := m.Conflicts
	if len(left) > 0 {
		files = left
	}
	return fmt.Errorf("afm merged the pull request's branch into the branch before its builder resumed, and the merge "+
		"was not resolved (conflicts in %s): %w", orNone(files), err)
}
