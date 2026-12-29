package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// doneLookback is how long after a run marked a ticket done the sweep
// still looks for its merge on GitHub when afm recorded none: a run's own
// poll marks a merge it sees done without recording it, and a person may
// have merged it outside afm. Older done tickets are left as
// they are, so the sweep does not read every merge afm ever saw.
const doneLookback = 24 * time.Hour

// mergeKinds are the events that record a ticket's merge.
var mergeKinds = []string{EventOperatorMerged, github.EventMerged, EventMergeNoticed}

// noticePRMerges records the merge of every ticket's pull request GitHub
// merged that afm recorded no merge for, with its commit, as afm merge
// records its own: one in review is marked done and moved to the tracker's
// done status, as for a held ticket merged outside afm. A ticket merged
// with gh pr merge left no record in afm. Only a ticket's newest row moves
// the tracker: an older run's row is of a ticket a newer run has taken up
// again, which its merge must not finish.
func (b *backend) noticePRMerges(ctx context.Context) error {
	runs, rows, err := b.runRows(ctx)
	if err != nil {
		return err
	}
	m := &merges{b: b, finders: map[string]mergeFinder{}}
	seen := map[string]bool{}
	var errs []error
	for i, r := range runs {
		for _, t := range rows[i] {
			newest := !seen[t.Key]
			seen[t.Key] = true
			if !b.mayHaveMerged(t) {
				continue
			}
			if err := m.recordPRMerge(ctx, r, t, newest); err != nil {
				errs = append(errs, fmt.Errorf("%s in run %d: %w", t.Key, r.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// mayHaveMerged is whether t's pull request may have merged with no merge
// recorded: it is in review, or its run marked it done lately.
func (b *backend) mayHaveMerged(t store.Ticket) bool {
	switch {
	case t.PR == 0:
		return false
	case t.State == scheduler.StateReview:
		return true
	}
	return t.State == scheduler.StateDone && b.now().Sub(t.UpdatedAt) < doneLookback
}

// mergedDone is afm merge's question about a producer built outside the
// merging run: merged when a run of afm's merged it (see lineStatesOf) or
// GitHub merged its pull request, whatever the tracker says yet; else
// tracker's answer. A read that fails leaves it to the tracker.
func (b *backend) mergedDone(tracker merge.Done) merge.Done {
	return func(ctx context.Context, key string) (bool, error) {
		if merged, _ := b.producerRead(ctx, key); merged {
			return true, nil
		}
		return tracker(ctx, key)
	}
}

// outsideOf is what afm merge reads of a producer not built in its run:
// mergedDone over tracker, and its pull request's state as producerRead
// says it.
func (b *backend) outsideOf(tracker merge.Done) outsideProducers {
	return outsideProducers{done: b.mergedDone(tracker), state: func(ctx context.Context, key string) string {
		_, state := b.producerRead(ctx, key)
		return state
	}}
}

// producerRead is whether a run of afm's merged key or GitHub merged its
// pull request, and where that pull request stands as the merge line says
// it: "#12 open on GitHub", "no pull request yet" when no run of afm's
// opened one, "" when afm's runs cannot be read. A read that fails is
// logged and counts as not merged.
func (b *backend) producerRead(ctx context.Context, key string) (merged bool, state string) {
	runs, rows, err := b.runRows(ctx)
	if err != nil {
		b.cfg.Log.Warn("read afm's runs for a producer", "ticket", key, "err", err)
		return false, ""
	}
	ls := lineStatesOf(runs, rows)
	c := &cycles{b: b, prs: ls.pr, read: map[string]github.Pull{}}
	state, merged = c.producerPR(ctx, key)
	return merged || ls.state[key] == scheduler.StateDone, state
}

// moveDoneIfNewest moves t to the tracker's done status, as moveDone, only
// when its row is the ticket's newest: an older run's row is of a ticket a
// newer run reopened, whose tracker status that run owns.
func (m *merges) moveDoneIfNewest(ctx context.Context, t store.Ticket, pr github.MergedPull, newest bool) error {
	if !newest {
		m.b.cfg.Log.Info("a newer run has the ticket: the tracker is left as it is", "ticket", t.Key, "pr", pr.Number)
		return nil
	}
	return m.moveDone(ctx, t)
}

// recordPRMerge records t's merge if GitHub merged its pull request and
// afm has no merge of it recorded in run r.
func (m *merges) recordPRMerge(ctx context.Context, r store.Run, t store.Ticket, newest bool) error {
	evs, err := m.b.st.ListSubjectEvents(ctx, r.ID, t.Key, mergeKinds...)
	if err != nil || len(evs) > 0 {
		return err //nolint:wrapcheck // store errors say what failed
	}
	prs, err := m.b.cfg.PRs(ticketRepo(r, t))
	if err != nil {
		return err
	}
	p, err := prs.Pull(ctx, t.PR)
	if err != nil || p.State != github.Merged {
		return err //nolint:wrapcheck // GitHub errors name the pull request
	}
	pr := github.MergedPull{Number: p.Number, URL: p.URL, MergeCommit: p.MergeCommit, Head: t.Branch}
	if t.State == scheduler.StateReview {
		// Only as the merge is recorded: a ticket already done may hold what
		// a tester has said since.
		m.keepMergeComments(ctx, r.ID, t.Key, p.Number)
		record, err := m.settleMove(ctx, r, t, func(ctx context.Context) error { return m.moveDoneIfNewest(ctx, t, pr, newest) })
		if err != nil || !record {
			return err
		}
		if err := m.b.st.MarkTicketMerged(ctx, r.ID, t.Key, scheduler.StateDone, t.Branch, t.PR); err != nil {
			return err //nolint:wrapcheck // store errors say what failed
		}
	}
	body, err := json.Marshal(mergeNoticed{PR: p.Number, URL: p.URL, Commit: p.MergeCommit, Was: t.State})
	if err != nil {
		return fmt.Errorf("record the merge: %w", err)
	}
	m.b.cfg.Log.Info("merged outside afm", "run", r.ID, "ticket", t.Key, "pr", p.Number, "commit", p.MergeCommit, "was", t.State)
	return m.b.event(ctx, r.ID, EventMergeNoticed, t.Key, string(body))
}
