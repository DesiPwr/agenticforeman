package scheduler

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/cmdout"
)

// mergeBeforePush brings the branch up to date with its base before a push
// when it must. It tries the merge of the base's newest commit
// without touching the branch: a clean one leaves the branch as it is, for
// the merge line to bring up to date, so its CI is not run again for other
// areas' files. A conflicting one is merged, its conflicts go to the
// builder to resolve, and the merge is reviewed again, so the push never
// carries a branch that cannot merge. refused, when set, is a push the
// repo's pre-push hook refused as not merging cleanly: the base is merged
// in then even when the dry merge is clean, as the hook knows better. A
// dry merge that fails is logged and the push goes on, as a hook refusing
// it comes back here.
func (j *job) mergeBeforePush(ctx context.Context, refused error) error {
	s, lane := j.s, j.lane()
	if lane.Bases == nil {
		return nil
	}
	dry, err := lane.Bases.DryCatchUp(ctx, j.sb)
	switch {
	case err != nil && refused == nil:
		s.log.Warn("try the base merge before the push", "ticket", j.t.Key, "err", err)
		return nil
	case err != nil:
		return fmt.Errorf("%w; and trying the merge of %s failed: %w", refused, lane.Base, err)
	case dry.Base == "" && refused != nil:
		return fmt.Errorf("the branch already holds %s's newest commit, so merging it cannot help: %w", lane.Base, refused)
	case dry.Base == "", len(dry.Conflicts) == 0 && refused == nil:
		return nil
	}
	why := fmt.Sprintf("before the push, a dry merge of %s conflicts in %s", lane.Base, list(dry.Conflicts))
	if refused != nil {
		why = fmt.Sprintf("the repo's pre-push hook refused the push: %v", refused)
	}
	return j.mergeForPush(ctx, why)
}

// cleanError is a stall's cause as people read it: the colour codes any
// command's output put in it removed. It keeps every line, as a review
// report's are each a finding; each command's output is cut to why where
// it is read (cmdout.Why). The cause stays reachable for errors.Is and As.
type cleanError struct{ err error }

func (e cleanError) Error() string { return cmdout.Strip(e.err.Error()) }
func (e cleanError) Unwrap() error { return e.err }

// cleanCause is cause with its colour codes removed, or cause itself when
// it has none.
func cleanCause(cause error) error {
	if cause == nil || cmdout.Strip(cause.Error()) == cause.Error() {
		return cause
	}
	return cleanError{err: cause}
}

// mergeForPush merges the base into the branch for the reason why, has
// the builder resolve any conflicts in a fix round, and reviews the merge
// again when it did.
func (j *job) mergeForPush(ctx context.Context, why string) error {
	s, lane := j.s, j.lane()
	merge, err := lane.Bases.CatchUp(ctx, j.sb)
	if err != nil {
		return fmt.Errorf("merge %s into the branch before the push (%s): %w", lane.Base, why, err)
	}
	if merge.Base == "" {
		return nil
	}
	s.log.Info("merging the base into the branch before the push", "ticket", j.t.Key, "base", merge.Base,
		"conflicts", merge.Conflicts, "why", why)
	resolved := len(merge.Conflicts) > 0
	if resolved {
		if err := j.resolveCaughtUp(ctx, merge); err != nil {
			return err
		}
		if err := j.review(ctx); err != nil {
			return fmt.Errorf("review after merging %s before the push: %w", lane.Base, err)
		}
	}
	s.baseMergeEvent(ctx, j.t.Key, BaseMerge{Merge: 1, Base: merge.Base, Conflicts: merge.Conflicts, Files: merge.Files,
		Reviewed: resolved, Reason: why})
	return nil
}
