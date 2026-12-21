package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// usageRefused reports whether a ticket's turn, its builder's or its
// review gate's, was refused for plan usage. Such a refusal is no stall
// and no reason to end the run: the ticket waits on usage and goes on by
// itself once usage falls under the run's limit.
func usageRefused(err error) bool {
	return errors.Is(err, runtime.ErrUsageCap)
}

// usageGoesOn ends a plan usage wait's text: what happens next.
const usageGoesOn = "; it goes on by itself once usage falls under the run's limit"

// usageWaits is why a ticket refused for plan usage waits, with the figure
// the refusal gave.
func usageWaits(cause error) string {
	msg := strings.TrimSuffix(cause.Error(), ": "+runtime.ErrUsageCap.Error())
	if i := strings.LastIndex(msg, "plan usage "); i >= 0 {
		msg = msg[i:]
	}
	return WaitPlanUsage + ": " + msg + usageGoesOn
}

// UsageWaitText is the wait a ticket refused for plan usage is saved with,
// for cause, the runtime's refusal.
func UsageWaitText(cause error) string { return usageWaits(cause) }

// UsageWaitFigure is the figure a plan usage wait names, such as "the
// conductor's plan usage 80% is at or over 80%", and whether waits is one.
// A wait for a pinned machine over the limit is one too, its figure naming
// that machine.
func UsageWaitFigure(waits string) (string, bool) {
	if pinned, ok := strings.CutPrefix(waits, WaitPinned+" "); ok {
		machine, why, _ := strings.Cut(pinned, ": ")
		figure, over := strings.CutPrefix(why, "its plan usage ")
		if !over {
			return "", false
		}
		return machine + "'s plan usage " + figure, true
	}
	rest, ok := strings.CutPrefix(waits, WaitPlanUsage+": ")
	if !ok {
		return "", false
	}
	figure, _, _ := strings.Cut(rest, "; ")
	return figure, true
}

// pauseForUsage is stall's record of a turn refused for plan usage: the
// ticket waits on usage, not stalled, and the owner is told it goes on by
// itself.
func (j *job) pauseForUsage(ctx context.Context, cause error, kept string) {
	why := usageWaits(cause)
	j.s.save(ctx, store.Ticket{Key: j.t.Key, State: StateQueued, Waits: why, Branch: j.sb.Branch, PR: j.pr, Attempts: j.attempts()})
	j.comment(ctx, fmt.Sprintf("afm paused this ticket: %v. It %s.\n\nWork is kept: %s.",
		cause, strings.TrimPrefix(why, "waits "), kept))
	j.s.log.Info("waits on plan usage", "ticket", j.t.Key, "err", cause)
}

// waitOnUsage queues a ticket refused for plan usage to go on once the
// capacity checks find usage under the run's limit, as a new ticket
// starts. It neither asks the architect nor uses the ticket's one retry,
// and nothing holds it for a person.
func (s *Scheduler) waitOnUsage(ctx context.Context, l *loop, st *stalled) {
	key := st.t.Key
	st.usage = true
	st.usageAt = s.cfg.Clock()
	l.retries[key] = st
	why := usageWaits(st.cause)
	s.markQueued(ctx, l, key, why)
	l.awaiting[key] = why
}

// usageDue reports whether a ticket waiting on usage may try again now.
// The capacity checks read usage before it starts; a run with none cannot
// read it, so it tries once a poll rather than on every pass.
func (s *Scheduler) usageDue(st *stalled) bool {
	return !st.usage || s.d.Capacity != nil || s.cfg.Clock().Sub(st.usageAt) >= s.cfg.PollInterval
}

// usageRetryElsewhere goes on with key, waiting on plan usage, on the
// machine it is placed on now when that is a worker, and reports whether
// it did or waits for its pinned machine. The usage gate is that
// machine's: the conductor's own usage holds only a turn on the conductor,
// which the caller's capacity check decides. A base update's kept merge
// goes on in the conductor's worktree, so it stays there.
//
// A stall whose next step is its review, of a ticket pinned to a worker,
// goes on the same way, its review placed on that worker rather than the
// retry held for a person to build it again; it uses the
// ticket's retry as any stall's does.
func (s *Scheduler) usageRetryElsewhere(ctx context.Context, l *loop, key string) bool {
	st := l.retries[key]
	if !s.goesOnElsewhere(ctx, st) {
		return false
	}
	// The worker builds on the pushed branch, so placement keeps the
	// ticket on the conductor while its worktree has commits not pushed.
	l.continuing[key] = &carried{run: s.cfg.RunID, branch: st.sb.Branch, pr: st.pr, attempt: st.attempt, review: st.reviewNext}
	p, worker, wait := s.whereNow(ctx, l, st.t)
	_, pinned := s.pinnedToWorker(ctx, key)
	switch {
	case wait != "" && pinned:
		delete(l.continuing, key)
		s.holdWaiting(ctx, l, key, slog.LevelInfo, wait)
		return true
	case wait != "" || worker == "" || !s.grantProduced(ctx, l, key):
		delete(l.continuing, key)
		return false
	}
	delete(l.retries, key)
	delete(l.left, key)
	delete(l.awaiting, key)
	s.retryTakesQueued(ctx, l, key)
	l.inflight[key] = true
	s.markRetried(ctx, st)
	s.recordPlaced(ctx, key, p)
	s.launch(ctx, l, st.t, worker)
	return true
}

// goesOnElsewhere is whether st's retry may go on on a worker: a turn plan
// usage refused, or a review next of a ticket pinned to a worker. A base
// update's kept merge stays in the conductor's worktree.
func (s *Scheduler) goesOnElsewhere(ctx context.Context, st *stalled) bool {
	if st.tip != "" || s.d.Workers == nil {
		return false
	}
	if st.usage {
		return true
	}
	if !st.reviewNext {
		return false
	}
	m, pinned := s.pinnedToWorker(ctx, st.t.Key)
	return pinned && m != ""
}

// goOnAfterUsage starts again the turn plan usage refused: a base update's
// review and push on its kept merge, or else a builder on the kept work.
func (s *Scheduler) goOnAfterUsage(ctx context.Context, l *loop, st *stalled) {
	if st.tip != "" && st.pr != 0 {
		go func() { l.results <- s.finishUpdate(ctx, st) }()
		return
	}
	s.place(ctx, st.t)
	bctx := l.stoppable(ctx, st.t.Key)
	l.movesInProgress(st.t.Key)
	go func() { l.results <- s.build(bctx, st.t, st) }()
}

// finishUpdate goes on with a base update plan usage refused: its merge is
// kept in the worktree, so the builder resolves what is still in conflict,
// the review gate runs on it, and it is pushed, as the update would have.
func (s *Scheduler) finishUpdate(ctx context.Context, st *stalled) result {
	j := &job{s: s, t: st.t, sb: st.sb, session: st.session, pr: st.pr, attempt: st.attempt, tip: st.tip}
	pr, err := j.finishMerge(ctx)
	return j.updated(ctx, pr, err, 0)
}

func (j *job) finishMerge(ctx context.Context) (github.PR, error) {
	lane := j.lane()
	if err := j.reopen(ctx); err != nil {
		return github.PR{}, fmt.Errorf("go on with the merge of %s once plan usage fell; recreate the worktree: %w", lane.Base, err)
	}
	left, err := lane.Bases.Unresolved(ctx, j.sb, j.tip)
	switch {
	case len(left) > 0:
		if err := j.resolve(ctx, sandbox.Merge{Tip: j.tip, Conflicts: left}); err != nil {
			return github.PR{}, err
		}
	case err != nil && !errors.Is(err, sandbox.ErrBaseNotMerged):
		return github.PR{}, fmt.Errorf("go on with the merge of %s once plan usage fell: %w", lane.Base, err)
	}
	if err := j.review(ctx); err != nil {
		return github.PR{}, fmt.Errorf("review after merging %s: %w", lane.Base, err)
	}
	if err := j.followBase(ctx, 1); err != nil {
		return github.PR{}, err
	}
	return j.pushMerge(ctx, fmt.Sprintf("The base branch moved and pull request %%s no longer merged cleanly. "+
		"afm merged %s into it with a merge commit; its review waited on plan usage and passed once usage fell, "+
		"and CI runs on the new commit. Approve and merge it once CI is green.", lane.Base))
}
