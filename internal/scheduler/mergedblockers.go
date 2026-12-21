package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// EventBlockerMerged is recorded under a waiting ticket when afm finds one
// of its blockers merged on GitHub while the tracker still lists it not
// done.
const EventBlockerMerged = "blocker_merged"

// blockerRecheck is how often a blocker not found merged is looked for
// again: each look is a GitHub search, and a run lists far more often.
const blockerRecheck = time.Minute

// MergedBlockers find a blocker's pull request merged on GitHub, so a
// blocker merged outside this server counts as done whatever its tracker
// status says: a ticket built by another machine's afm and merged by
// hand is left In Progress, and would keep its dependants waiting. repo is
// the waiting ticket's, empty for the run's own. A blocker whose repo the
// run does not hold is not found.
type MergedBlockers interface {
	MergedBlocker(ctx context.Context, repo, blocker string) (BlockerPR, bool, error)
}

// withMergedBlockers moves each blocked ticket whose every unfinished
// blocker GitHub has merged into ready, and takes the merged ones from the
// blockers of the rest.
func (s *Scheduler) withMergedBlockers(ctx context.Context, l *loop, set tracker.ReadySet) tracker.ReadySet {
	if s.d.MergedBlockers == nil || len(set.Blocked) == 0 {
		return set
	}
	var still []tracker.Blocked
	for _, b := range set.Blocked {
		var open []string
		for _, by := range b.By {
			if !s.blockerMerged(ctx, l, b.Key, by) {
				open = append(open, by)
			}
		}
		if len(open) == 0 {
			set.Ready = append(set.Ready, b.Ticket)
			continue
		}
		b.By = open
		still = append(still, b)
	}
	set.Blocked = still
	return set
}

// blockerMerged reports whether GitHub has blocker merged for ticket. The
// first time it is found, it is moved to done in the tracker; the first
// time for each ticket, the ticket's timeline says so. A read that fails
// is logged and counts as not merged.
func (s *Scheduler) blockerMerged(ctx context.Context, l *loop, ticket, blocker string) bool {
	pr, ok := l.mergedBlockers[blocker]
	if !ok {
		now := s.cfg.Clock()
		if last, looked := l.blockerLooked[blocker]; looked && now.Sub(last) < blockerRecheck {
			return false
		}
		l.blockerLooked[blocker] = now
		found, merged, err := s.d.MergedBlockers.MergedBlocker(ctx, s.repoOf(ticket), blocker)
		if err != nil {
			s.log.Warn("look for a blocker's pull request merged on GitHub", "ticket", ticket, "blocker", blocker, "err", err)
			return false
		}
		if !merged {
			return false
		}
		pr = found
		l.mergedBlockers[blocker] = pr
		s.moveBlockerDone(ctx, pr)
	}
	noted := ticket + " " + blocker
	if !l.blockerNoted[noted] {
		l.blockerNoted[noted] = true
		s.log.Info("blocker found merged on GitHub", "ticket", ticket, "blocker", blocker, "pr", pr.PR, "commit", pr.MergeCommit)
		s.appendEvent(ctx, store.Event{Kind: EventBlockerMerged, Subject: ticket, Body: blockerMergedText(pr)})
	}
	return true
}

// blockerMergedText is the timeline's line for a blocker found merged.
func blockerMergedText(pr BlockerPR) string {
	return fmt.Sprintf("Its blocker %s was found merged on GitHub: pull request #%d in %s as %s, so it waits for it no longer.",
		pr.Key, pr.PR, pr.Repo, pr.MergeCommit)
}

// moveBlockerDone moves a blocker found merged to the tracker's done
// status with a "Merged:" comment, as afm does for its own tickets. A
// workflow with no move straight there, as Jira's from To Do, goes through
// the in-progress status. A move the tracker refuses is logged: the
// ticket waiting on it starts all the same.
func (s *Scheduler) moveBlockerDone(ctx context.Context, pr BlockerPR) {
	done := s.cfg.DoneState
	if done == "" {
		return
	}
	err := s.d.Tracker.MoveTo(ctx, pr.Key, done)
	if err != nil && s.cfg.InProgressState != "" {
		if s.d.Tracker.MoveTo(ctx, pr.Key, s.cfg.InProgressState) == nil {
			err = s.d.Tracker.MoveTo(ctx, pr.Key, done)
		}
	}
	if err != nil {
		s.log.Warn("move a blocker merged on GitHub to done", "blocker", pr.Key, "status", done, "err", err)
		return
	}
	msg := fmt.Sprintf("Merged: %s as %s. afm found it merged on GitHub while the tracker had it not done.", pr.URL, pr.MergeCommit)
	if err := s.d.Tracker.Comment(ctx, pr.Key, msg); err != nil {
		s.log.Warn("comment on a blocker merged on GitHub", "blocker", pr.Key, "err", err)
	}
}
