package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// planQAReworks files a QA rework on run r for each ticket p plans whose
// tracker history moved it to the QA failed status since its last merge,
// whoever moved it back to ready. afm's own QA pickup only takes
// tickets it merged, so a ticket merged outside this afm and moved to ready
// by hand reached its builder with no QA notes. The rework is the bounce
// the pickup files, on the planned run: its builder gets the comments
// since the merge as the tester's, on a new branch from the base. A
// tracker with no history, or a pack with no QA failed status, plans as
// before. A history that cannot be read is logged and the ticket planned
// as before, since a build without the notes is still a build.
func planQAReworks(ctx context.Context, st *store.Store, r store.Run, p plan.Plan, tr readyLister, qaFailed, done string) error {
	hr, ok := tr.(tracker.HistoryReader)
	if !ok || qaFailed == "" {
		return nil
	}
	var errs []error
	for _, e := range p.Tickets {
		h, err := hr.History(ctx, e.Key)
		if errors.Is(err, tracker.ErrUnsupported) {
			return nil
		}
		if err != nil {
			slog.WarnContext(ctx, "read a planned ticket's history for a QA failure", "ticket", e.Key, "err", err)
			continue
		}
		if err := fileQARework(ctx, st, r, e.Key, h, qaFailed, done); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

// fileQARework files key's QA rework on run r when its history h shows it
// failed QA since its last merge, unless a QA rework no run has taken yet
// is already filed, as afm's own pickup files one.
func fileQARework(ctx context.Context, st *store.Store, r store.Run, key string, h []tracker.Activity, qaFailed, done string) error {
	said, ok := qaRework(h, qaFailed, done)
	if !ok {
		return nil
	}
	rs, err := st.ListResumes(ctx, key)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	round := 1
	for _, x := range rs {
		if x.Round == 0 {
			continue
		}
		if x.TakenBy == 0 {
			return nil
		}
		round = max(round, x.Round+1)
	}
	by := bouncedBy(said)
	_, err = st.RequestResume(ctx, store.Resume{RunID: r.ID, TicketKey: key, By: by, Note: bounceNote(said),
		Reason: "it was moved to " + qaFailed + " before it was planned", Round: round})
	return err //nolint:wrapcheck // as above
}

// qaRework reads a ticket's history: true when it moved to the status
// qaFailed after its last merge, with the comments since that merge. With no
// merge in the history, every comment is since it.
func qaRework(h []tracker.Activity, qaFailed, done string) ([]bounceComment, bool) {
	merged, failed := lastMerge(h, done), -1
	for i, a := range h {
		if a.Moved != "" && strings.EqualFold(a.Moved, qaFailed) {
			failed = i
		}
	}
	if failed < 0 || failed < merged {
		return nil, false
	}
	return commentsOf(h[merged+1:]), true
}

// lastMerge is where h last shows a merge, a move to done or an older afm's
// merge comment; -1 for none.
func lastMerge(h []tracker.Activity, done string) int {
	for i := len(h) - 1; i >= 0; i-- {
		a := h[i]
		if (a.Moved != "" && done != "" && strings.EqualFold(a.Moved, done)) ||
			(a.Moved == "" && strings.HasPrefix(a.Comment.Body, mergedPrefix)) {
			return i
		}
	}
	return -1
}

// commentsOf are the comments of h that say something.
func commentsOf(h []tracker.Activity) []bounceComment {
	out := []bounceComment{}
	for _, a := range h {
		if body := strings.TrimSpace(a.Comment.Body); a.Moved == "" && body != "" {
			out = append(out, bounceComment{Author: a.Comment.Author, Body: body})
		}
	}
	return out
}
