package scheduler

import (
	"context"
	"errors"
	"fmt"
)

// catchUp merges the base into the ticket's branch before its builder
// starts or resumes on it, as a base update would: a retry, a resume or an
// applied decision may find a branch cut before a producer merged, and a
// builder may not merge the base itself. A branch the base is already part
// of is left alone, as is one continued after a restart whose dry merge of
// the base is clean (restartMerge). A merge that fails is logged and the
// build goes on as it would have without it.
func (j *job) catchUp(ctx context.Context) {
	s, bases := j.s, j.lane().Bases
	// git refuses a merge while the pull request's branch is still in
	// conflict; the builder resolves that first and the base comes in
	// before the push.
	if bases == nil || j.pullConflicts() {
		return
	}
	why, merging := j.restartMerge(ctx)
	if !merging {
		return
	}
	merge, err := bases.CatchUp(ctx, j.sb)
	if err != nil {
		s.log.Warn("merge the base into the branch before its builder resumes", "ticket", j.t.Key, "err", err)
		return
	}
	if merge.Base == "" {
		return
	}
	j.caughtUp = &merge
	s.baseMergeEvent(ctx, j.t.Key, BaseMerge{Merge: 1, Base: merge.Base, Conflicts: merge.Conflicts, Files: merge.Files, Reason: why})
	s.log.Info("base merged into the branch before its builder resumes", "ticket", j.t.Key, "base", merge.Base,
		"conflicts", merge.Conflicts, "why", why)
}

// restartMerge decides whether a build continued after afm restarted
// merges its base before its builder resumes, and says why. Its branch is
// left as it is when a dry merge of the base is clean, so the builder does
// not run every check again for files from other areas; the merge line
// brings it up to date before the push or merge. A conflicting base is
// merged, so the builder resolves it before it goes on. Any other build,
// or a dry merge that fails, merges as before.
func (j *job) restartMerge(ctx context.Context) (string, bool) {
	if j.carried == nil || !j.carried.restarted {
		return "", true
	}
	s := j.s
	dry, err := j.lane().Bases.DryCatchUp(ctx, j.sb)
	if err != nil {
		s.log.Warn("try the base merge before a continued builder resumes", "ticket", j.t.Key, "err", err)
		return "the dry merge of the base failed, so afm merged it", true
	}
	if dry.Base == "" {
		return "", false
	}
	if len(dry.Conflicts) > 0 {
		return fmt.Sprintf("continued after a restart, and a dry merge of the base conflicts in %s", list(dry.Conflicts)), true
	}
	why := "continued after a restart, and a dry merge of the base was clean: the branch is left as it is " +
		"and brought up to date before its push or merge"
	s.baseNotMergedEvent(ctx, j.t.Key, BaseNotMerged{Base: dry.Base, Reason: why})
	s.log.Info("base not merged into the branch before its builder resumes", "ticket", j.t.Key, "base", dry.Base, "why", why)
	return "", false
}

// catchUpNote tells the builder the base moved and what came in, or what
// conflicts it is to resolve first.
func (j *job) catchUpNote() string {
	m := j.caughtUp
	if m == nil {
		return ""
	}
	base := j.lane().Base
	if len(m.Conflicts) > 0 {
		return fmt.Sprintf("\nThe base branch moved since this branch was cut, so afm merged %s into it. "+
			"The merge conflicts in: %s. First resolve the conflicts so both sides' intent is kept and commit the merge. "+
			"Keep it a merge commit: never rebase, reset or force push. Then carry on with the ticket.\n", base, list(m.Conflicts))
	}
	return fmt.Sprintf("\nThe base branch moved since this branch was cut, so afm merged %s into it with a merge commit "+
		"before you began. It brought in these commits: %s. Files it changed: %s. "+
		"Build on what came in; never rebase, reset or force push.\n", base, orNone(m.Commits), orNone(m.Files))
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return list(xs)
}

// checkCaughtUp checks, after the builder's turns, that the catch-up merge
// is committed with nothing left in conflict and was not replaced by a
// rebase, and the same of the pull request's branch merged in before it.
func (j *job) checkCaughtUp(ctx context.Context) error {
	if err := j.checkPulled(ctx); err != nil {
		return err
	}
	m := j.caughtUp
	if m == nil {
		return nil
	}
	lane := j.lane()
	left, err := lane.Bases.Resolved(ctx, j.sb, *m)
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
	return fmt.Errorf("afm merged %s into the branch before its builder resumed, and the merge was not resolved "+
		"(conflicts in %s): %w", lane.Base, orNone(files), err)
}
