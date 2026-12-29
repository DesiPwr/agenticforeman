package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// MergeCommentStore keeps what a ticket's comments were at its merge.
// *store.Store is one.
type MergeCommentStore interface {
	SaveMergeComments(ctx context.Context, runID int64, key string, pr int, said []store.SaidComment) error
	MergeComments(ctx context.Context, key string, pr int) ([]store.SaidComment, error)
}

// KeepMergeComments saves the comments ticket key has as the merge of its
// pull request pr is recorded, before it moves to done and a tester answers.
// A tracker that reads no comments has none to keep, and a merge already
// kept is not read again.
func KeepMergeComments(ctx context.Context, st MergeCommentStore, tr any, runID int64, key string, pr int) error {
	lister, ok := tr.(tracker.CommentLister)
	if !ok || pr == 0 {
		return nil
	}
	_, err := st.MergeComments(ctx, key, pr)
	if !errors.Is(err, store.ErrNotFound) {
		return err //nolint:wrapcheck // store errors say what failed
	}
	all, err := lister.Comments(ctx, key)
	if err != nil {
		return fmt.Errorf("read %s's comments at its merge: %w", key, err)
	}
	said := make([]store.SaidComment, len(all))
	for i, c := range all {
		said[i] = store.SaidComment{Author: c.Author, Body: c.Body}
	}
	return st.SaveMergeComments(ctx, runID, key, pr, said) //nolint:wrapcheck // as above
}

// keepMergeComments is KeepMergeComments for a run. A failure is logged: the
// merge stands, and a later bounce says it could not tell the comments apart.
func (s *Scheduler) keepMergeComments(ctx context.Context, key string, pr int) {
	st, ok := s.d.Store.(MergeCommentStore)
	if !ok {
		return
	}
	if err := KeepMergeComments(ctx, st, s.d.Tracker, s.cfg.RunID, key, pr); err != nil {
		s.log.Warn("keep a merged ticket's comments", "ticket", key, "pr", pr, "err", err)
	}
}
