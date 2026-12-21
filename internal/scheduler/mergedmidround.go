package scheduler

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventEndedOnMerge says a round or turn that was running on a ticket
// ended without pushing or opening anything, as the ticket's pull request
// merged meanwhile. The run then moves the ticket to done as for
// any merge.
const EventEndedOnMerge = "ended_on_merge"

// mergedReader reads whether a pull request has merged. *ship.Publisher is
// one; a Shipper without it is asked only by its Publish.
type mergedReader interface {
	Merged(ctx context.Context, pr int) (github.Status, bool, error)
}

// ownPR is the ticket's own pull request, 0 for none. A ticket QA sent back
// follows the merged pull request it was sent back from, which is not its
// own to end on.
func (j *job) ownPR() int {
	if j.bounced() && j.pr == j.follows() {
		return 0
	}
	return j.pr
}

// mergedMeanwhile reports whether the ticket's own pull request has merged,
// as it may have while a round or turn ran on it. A failed read is logged
// and taken as not merged: Publish reads it again before it opens anything.
func (j *job) mergedMeanwhile(ctx context.Context) (github.PR, bool) {
	own := j.ownPR()
	m, ok := j.lane().Shipper.(mergedReader)
	if own == 0 || !ok {
		return github.PR{}, false
	}
	st, merged, err := m.Merged(ctx, own)
	if err != nil {
		j.s.log.Warn("read whether the pull request merged before the push", "ticket", j.t.Key, "pr", own, "err", err)
		return github.PR{}, false
	}
	return github.PR{Number: own, URL: st.URL}, merged
}

// endMerged ends a round or turn whose pull request pr merged while it
// ran: it says so, and hands the ticket back on pr, which the run's next
// poll finds merged and moves to done, Done in the tracker with it.
func (j *job) endMerged(ctx context.Context, pr github.PR) github.PR {
	s := j.s
	body := fmt.Sprintf("pull request #%d merged while afm was working on it; afm pushed nothing more and opened no other pull request", pr.Number)
	if _, err := s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: EventEndedOnMerge, Subject: j.t.Key, Body: body}); err != nil {
		s.log.Warn("record a round ended on its merge", "ticket", j.t.Key, "err", err)
	}
	s.log.Info("its pull request merged while a round ran; nothing more pushed or opened", "ticket", j.t.Key, "pr", pr.Number)
	j.pr = pr.Number
	j.saveState(ctx, StateReview, pr.Number)
	if err := j.lane().Sandboxes.Ready(ctx, j.sb); err != nil {
		s.log.Warn("tear down sandbox", "ticket", j.t.Key, "err", err)
	}
	return pr
}
