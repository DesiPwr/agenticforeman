package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// workerResume is the newest person's resume of t no run has taken, which a
// build on a worker tells its builder of, as a conductor build's
// takeResume does; nil when there is none. A tester's QA bounce is left for
// the conductor's bounce turn. It is read, not taken, so a worker that
// refuses the ticket leaves it for the conductor's build.
func (s *Scheduler) workerResume(ctx context.Context, t tracker.Ticket) *store.Resume {
	r := (&job{s: s, t: t}).pendingResume(ctx)
	if r == nil || r.Round > 0 {
		return nil
	}
	return r
}

// tookOnWorker takes key's resume r for this run once a worker had its
// build, and says so on the ticket's timeline as a conductor build does.
func (s *Scheduler) tookOnWorker(ctx context.Context, key string, r *store.Resume) {
	if r == nil {
		return
	}
	taken, err := s.d.Store.TakeResume(ctx, s.cfg.RunID, key)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		s.log.Warn("take the resume request", "ticket", key, "err", err)
		return
	}
	j := &job{s: s, t: tracker.Ticket{Key: key}}
	j.resumedEvent(ctx, resumeBody{By: taken.By, Note: taken.Note, Reason: taken.Reason, Waits: taken.Waits,
		Ref: taken.Ref, FromRun: taken.RunID})
}

// resumedNote is a person's note given with a resume, as a worker's builder
// is told it; "" when the resume had none.
func resumedNote(r *store.Resume) string {
	if r == nil || strings.TrimSpace(r.Note) == "" {
		return ""
	}
	return fmt.Sprintf("%s, resuming it: %s", cmp.Or(r.By, "a person"), strings.TrimSpace(r.Note))
}

// noteBrief tells a worker's builder of a person's note on a ticket with no
// earlier work to build on, which earlierBrief would tell it of otherwise.
func noteBrief(note string) string {
	if note == "" {
		return ""
	}
	return fmt.Sprintf("\n## A person's note\n\nThe latest note from a person: %s\n", note)
}
