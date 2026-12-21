package scheduler

import (
	"context"
	"maps"
	"slices"
)

// A ticket held behind another on a surface waits only while the other may
// still change it. Once the other's pull request is open and its changed
// files leave the surface alone, the waiting ticket starts then, not after
// the merge: otherwise it waits behind an open pull request for a file it
// never touches.
// Both then build from the base, and the second to merge is brought up to
// date with it first, as any open pull request is when the base moves.

// PRFiles lists the files a pull request changes. *github.Client is one.
type PRFiles interface {
	ChangedFiles(ctx context.Context, number int) ([]string, error)
}

// prFiles are an open pull request's changed files as last read, at the
// head its checks last showed; err is why the last read failed, logged once.
type prFiles struct {
	read  bool
	head  string
	files []string
	err   string
}

// readReviewFiles reads the changed files of each open pull request not
// read at its current head: once when it opens, and again after a push. A
// failed read is tried again next tick; until one succeeds the pull
// request is taken to change every surface, so nobody passes it.
func (s *Scheduler) readReviewFiles(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		w := l.waiting[key]
		src := s.lane(key).PRFiles
		if src == nil || w.pr == 0 || (w.files.read && w.files.head == w.ci.head) {
			continue
		}
		got, err := src.ChangedFiles(ctx, w.pr)
		if err != nil {
			if msg := err.Error(); msg != w.files.err {
				s.log.Warn("read the files a pull request changes", "ticket", key, "pr", w.pr, "err", err)
				w.files.err = msg
				l.waiting[key] = w
			}
			continue
		}
		w.files = prFiles{read: true, head: w.ci.head, files: got}
		l.waiting[key] = w
		s.recordEvent(ctx, key, EventPRFiles, PRFilesBody{Head: w.ci.head, Files: got})
		s.log.Info("read the files a pull request changes", "ticket", key, "pr", w.pr, "files", len(got))
	}
}

// leavesAlone reports whether holder's pull request is open and its
// changed files, as read, leave surface untouched, so a ticket held behind
// it there need wait no longer.
func (s *Scheduler) leavesAlone(l *loop, holder, surface string) bool {
	w, open := l.waiting[holder]
	if !open || !w.files.read {
		return false
	}
	p := s.planNow()
	return p != nil && p.Untouched(surface, w.files.files)
}
