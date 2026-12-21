package scheduler

import (
	"context"
	"fmt"
)

// gateMergeReason is why a base merge made for the review gate was made.
const gateMergeReason = "the base moved while the ticket built, so afm merged it before the review gate's checks"

// mergeForGate is the review gate's MergeBase: it merges the base's newest
// commit into the branch when the base moved, so the gate's checks judge
// the branch as it would merge rather than failing on a base the builder
// never saw. Conflicts go to the builder as a base-merge task,
// not a fix round, and the merge is recorded as base_merged. A base update
// merges and follows the base itself, so its gate merges nothing. A merge
// that cannot be tried is logged and the checks run on the branch as it
// is, as before.
func (j *job) mergeForGate(ctx context.Context) (bool, error) {
	s, lane := j.s, j.lane()
	if lane.Bases == nil || j.tip != "" {
		return false, nil
	}
	merge, err := lane.Bases.CatchUp(ctx, j.sb)
	if err != nil {
		s.log.Warn("merge the base into the branch before the review gate's checks", "ticket", j.t.Key, "err", err)
		return false, nil
	}
	if merge.Base == "" {
		return false, nil
	}
	s.log.Info("base moved while the ticket built; merging it before the review gate's checks", "ticket", j.t.Key,
		"base", merge.Base, "conflicts", merge.Conflicts)
	if len(merge.Conflicts) > 0 {
		if err := j.resolveCaughtUp(ctx, merge); err != nil {
			return false, fmt.Errorf("the base moved while the ticket built: %w", err)
		}
	}
	s.baseMergeEvent(ctx, j.t.Key, BaseMerge{Merge: 1, Base: merge.Base, Conflicts: merge.Conflicts, Files: merge.Files,
		Reviewed: true, Reason: gateMergeReason})
	return true, nil
}
