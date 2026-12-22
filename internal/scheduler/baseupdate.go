package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// checkBase checks each open pull request against the remote base branch
// once per base commit, so a moved base is noticed within one poll. The base
// is fetched once a poll, not on every pass of the loop. One that no longer
// merges cleanly leaves waiting while the base is merged into it
// (updateBase), once nothing in its conflict set is building and it holds
// the leases the plan gives it, as a build would. A failed check is logged
// and tried again next poll.
//
// Each repo of the run has its own base, fetched once a poll while one of
// its pull requests is open; one that cannot be read leaves its pull
// requests for the next poll.
func (s *Scheduler) checkBase(ctx context.Context, l *loop) {
	if len(l.waiting) == 0 || l.stopErr != nil {
		return
	}
	unread := map[string]bool{}
	if l.baseDue {
		l.baseDue = false
		retryFailedChecks(l)
		unread = s.fetchBases(ctx, l)
	}
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		name := s.laneOf(key)
		if s.laneNamed(name).Bases != nil && !unread[name] && l.headOf(name) != "" {
			s.checkWaiting(ctx, l, key)
		}
	}
}

// fetchBases fetches the base of each repo with an open pull request, and
// returns the repos whose base could not be read.
func (s *Scheduler) fetchBases(ctx context.Context, l *loop) map[string]bool {
	names := map[string]bool{}
	for key := range l.waiting {
		names[s.laneOf(key)] = true
	}
	unread := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		bases := s.laneNamed(name).Bases
		if bases == nil {
			continue
		}
		head, err := bases.BaseHead(ctx)
		if err != nil {
			s.log.Warn("read the base branch", "repo", name, "err", err)
			unread[name] = true
			continue
		}
		l.setHead(name, head)
	}
	return unread
}

// headOf is the base commit last fetched in the named repo, "" for the
// run's own.
func (l *loop) headOf(name string) string {
	if name == "" {
		return l.baseHead
	}
	return l.laneHeads[name]
}

func (l *loop) setHead(name, head string) {
	if name == "" {
		l.baseHead = head
		return
	}
	l.laneHeads[name] = head
}

// retryFailedChecks makes each pull request whose last conflict check failed
// due for another, once a poll.
func retryFailedChecks(l *loop) {
	for key, w := range l.waiting {
		if w.checkFailed {
			w.checked = ""
			l.waiting[key] = w
		}
	}
}

// checkWaiting checks one open pull request against the fetched base, once
// per base commit, and starts its update if it conflicts and may start.
func (s *Scheduler) checkWaiting(ctx context.Context, l *loop, key string) {
	head := l.headOf(s.laneOf(key))
	fresh := l.waiting[key].checked != head
	if fresh {
		if !s.readConflicts(ctx, l, key) {
			return
		}
		if w := l.waiting[key]; len(w.conflicts) > 0 {
			s.log.Info("base moved; pull request no longer merges cleanly", "ticket", key, "pr", w.pr, "files", w.conflicts)
		}
	}
	if len(l.waiting[key].conflicts) == 0 || !s.mayUpdateTurn(ctx, l, key, turnCatchUp) {
		return
	}
	// Read on an earlier pass, while the update waited: a person may have
	// resolved the conflict by pushing to the pull request since.
	if !fresh && (!s.readConflicts(ctx, l, key) || len(l.waiting[key].conflicts) == 0) {
		s.endLeases(ctx, key)
		delete(l.awaiting, key)
		if w := l.waiting[key]; !w.checkFailed {
			s.log.Info("pull request merges cleanly again; no base update needed", "ticket", key, "pr", w.pr)
		}
		return
	}
	w := l.waiting[key]
	delete(l.waiting, key)
	delete(l.awaiting, key)
	l.inflight[key] = true
	if s.workerBaseRoundsSpent(ctx, l, key) {
		rounds := l.workerBaseRounds[key]
		go func() { l.results <- s.stallWorkerBase(ctx, w, rounds) }()
		return
	}
	rctx := l.stoppableRound(ctx, key)
	go func() { l.results <- s.updateBase(rctx, w, head, w.conflicts) }()
}

// readConflicts checks the pull request against the fetched base and
// records what it conflicts in. A failed check is logged, records no
// conflicts, and is tried again next poll (retryFailedChecks), not on every
// pass of the loop: a deleted branch would otherwise fail on each one.
func (s *Scheduler) readConflicts(ctx context.Context, l *loop, key string) bool {
	w := l.waiting[key]
	name := s.laneOf(key)
	conflicts, err := s.laneNamed(name).Bases.Conflicts(ctx, w.sb)
	w.checked, w.conflicts, w.checkFailed = l.headOf(name), conflicts, err != nil
	l.waiting[key] = w
	if err == nil && len(conflicts) == 0 {
		delete(l.workerBaseRounds, key)
	}
	if err != nil {
		s.log.Warn("check pull request against the base", "ticket", key, "err", err)
		return false
	}
	return true
}

// mayUpdate reports whether a waiting pull request's update (a base update,
// a CI fix round or a contract rebuild) may start: nothing in its conflict
// set is building, a builder is free, the machine has room for it (the
// capacity checks), and it was granted the surfaces
// the plan says it produces. Its builder edits them again, so it waits for
// them as a build does. A ticket that waits stays in review, with each new
// reason logged once.
func (s *Scheduler) mayUpdate(ctx context.Context, l *loop, key string) bool {
	return s.mayUpdateTurn(ctx, l, key, "")
}

// mayUpdateTurn is mayUpdate for turn, one a usage move may take off the
// conductor; "" for an update that stays there. A turn that moved
// returns false, as it has started elsewhere.
func (s *Scheduler) mayUpdateTurn(ctx context.Context, l *loop, key, turn string) bool {
	b, ok := s.updateBlock(ctx, l, key, turn)
	if b.moved {
		return false
	}
	if !ok && l.awaiting[key] != b.why {
		l.awaiting[key] = b.why
		s.log.Log(ctx, b.level, "base update waits", append([]any{"ticket", key, "reason", b.why}, b.attrs()...)...)
	}
	return ok
}

// block is why a waiting pull request's update may not start: why in
// words, logged at level, and the ticket holding the surface it waits
// for, with err from the store when there is one.
type block struct {
	why     string
	level   slog.Level
	holder  string
	surface string
	err     error
	// noBuilder says it waits for a free builder, which new work leaves
	// a fix round.
	noBuilder bool
	// moved says the turn moved to another machine for plan usage and has
	// started there: it waits for nothing.
	moved bool
}

func (b block) attrs() []any {
	if b.err == nil {
		return nil
	}
	return []any{"err", b.err}
}

// updateBlock is mayUpdate's check, saying what blocks the update; ok is
// true when nothing does, the surfaces it produces then granted.
func (s *Scheduler) updateBlock(ctx context.Context, l *loop, key, turn string) (block, bool) {
	if why, busy := s.builderBusy(ctx, l, key); busy {
		return block{why: WaitBuilderRunning + ": " + why}, false
	}
	if other, surface, ok := s.conflictWith(l, key); ok {
		delete(l.updateQueued, key)
		return block{why: "its conflict set is building", holder: other, surface: surface}, false
	}
	if b, ok := s.fixBlock(ctx, l, key, turn); !ok {
		return b, false
	}
	if s.d.Surfaces == nil {
		return block{}, true
	}
	granted, err := s.d.Surfaces.GrantProducedLeasesBeside(ctx, s.cfg.RunID, key, s.beside(key))
	if err != nil {
		s.roomUnused(l)
	}
	var held *store.LeaseHeldError
	switch {
	case errors.As(err, &held):
		return block{why: held.Waits(), holder: held.Holder, surface: held.Surface, err: err}, false
	case errors.Is(err, store.ErrLeaseHeld):
		return block{why: "waits for a surface it produces", err: err}, false
	case err != nil:
		return block{why: "could not get the surfaces it produces", level: slog.LevelWarn, err: err}, false
	}
	s.logGranted(key, granted)
	return block{}, true
}

// fixBlock is updateBlock for a CI or review fix round on an open pull
// request: it needs a free builder and room, but neither its
// conflict set nor its surfaces. Its fix may touch none of them, so it
// starts with no lease and leases what its push touches (leasePush).
// turn names it, for a usage move to take it off a conductor at or over
// the plan usage limit; "" keeps it on the conductor.
func (s *Scheduler) fixBlock(ctx context.Context, l *loop, key, turn string) (block, bool) {
	if why, ok := s.mergeUnderWay(l, key); ok {
		return block{why: why}, false
	}
	// A ticket pinned to a worker builds every turn there: the round needs
	// that worker free, not a conductor builder.
	if m, ok := s.pinnedToWorker(ctx, key); ok {
		return s.pinnedRoundBlock(ctx, l, key, m)
	}
	// Plan usage comes before a builder: a conductor over the limit runs
	// no turn, however many builders it has free. A ticket pinned to the
	// conductor waits for it instead of moving.
	if s.pinnedToConductor(ctx, key) {
		if why := s.conductorOverUsage(ctx, l, key); why != "" {
			return block{why: why}, false
		}
	} else if turn != "" {
		if b, handled := s.usageTurn(ctx, l, key, turn); handled {
			return b, false
		}
	}
	// Its builder takes turns again, so it needs a free one like any build,
	// and waiting for one asks the scaler for another.
	if s.conductorFull(l) {
		l.updateQueued[key] = true
		return block{why: "every builder is busy", noBuilder: true}, false
	}
	delete(l.updateQueued, key)
	if why, ok := s.checkRoom(ctx, l, key); !ok {
		return block{why: why}, false
	}
	return block{}, true
}

// mayFix is mayUpdate for a review fix round: fixBlock's check, each new
// reason it waits logged once.
func (s *Scheduler) mayFix(ctx context.Context, l *loop, key string) bool {
	b, ok := s.fixBlock(ctx, l, key, turnReviewFix)
	l.queueFix(fixFromChanges, key, !ok && b.noBuilder)
	if !ok && !b.moved && l.awaiting[key] != b.why {
		l.awaiting[key] = b.why
		s.log.Log(ctx, b.level, "fix round waits", append([]any{"ticket", key, "reason", b.why}, b.attrs()...)...)
	}
	return ok
}

// updateBase merges the base into a waiting pull request's branch, has
// its builder resolve any conflicts, reviews and pushes it again, and
// tells the owner. Anything that goes wrong stalls the ticket with its
// worktree kept; its pull request stays open for a person. Stopping afm
// interrupts it instead.
func (s *Scheduler) updateBase(ctx context.Context, w waitingPR, head string, conflicts []string) result {
	prompt := func() string { return baseRoundPrompt(s.lane(w.t.Key).Base, conflicts) }
	if r, ok := s.onPinnedWorkerMerging(ctx, w, prompt, w.ci.rounds, true); ok {
		return r
	}
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt, base: head}
	pr, err := j.mergeBase(ctx, conflicts)
	return j.updated(ctx, pr, err, w.ci.rounds)
}

// mergeAgain retries a base update the moving base stalled: it merges the
// base again into the kept worktree, without a new builder, and pushes.
func (s *Scheduler) mergeAgain(ctx context.Context, st *stalled) result {
	j := &job{s: s, t: st.t, sb: st.sb, session: st.session, pr: st.pr, attempt: st.attempt, tip: st.tip}
	pr, err := j.followAgain(ctx)
	return j.updated(ctx, pr, err, 0)
}

// updated is a base update's result: the pull request waiting again,
// interrupted by a stop, or stalled.
func (j *job) updated(ctx context.Context, pr github.PR, err error, ciRounds int) result {
	key := j.t.Key
	switch {
	case err == nil:
		return result{key: key, t: j.t, sb: j.sb, pr: &pr, session: j.session, checked: j.base, ciRounds: ciRounds, attempt: j.attempt}
	case ctx.Err() != nil:
		j.interrupt(ctx, err)
		return result{key: key, sb: j.sb, err: err}
	}
	return j.stalledResult(ctx, err)
}

// reopen brings back the worktree, torn down when the pull request opened
// or kept by a stall, on the ticket's own branch.
func (j *job) reopen(ctx context.Context) error {
	j.saveState(ctx, StateBuilding, j.pr)
	sb, err := j.lane().Sandboxes.Create(ctx, j.t.Key, j.t.Title)
	if sb.Dir != "" {
		j.sb = sb
	}
	return err //nolint:wrapcheck // each caller says what it recreated the worktree for
}

func (j *job) mergeBase(ctx context.Context, conflicts []string) (github.PR, error) {
	lane := j.lane()
	if err := j.reopen(ctx); err != nil {
		return github.PR{}, fmt.Errorf("base %s moved and the pull request conflicts in %s; recreate the worktree: %w",
			lane.Base, list(conflicts), err)
	}
	merge, err := lane.Bases.MergeBase(ctx, j.sb)
	if errors.Is(err, sandbox.ErrBranchMoved) {
		return github.PR{}, fmt.Errorf("base %s moved and the pull request conflicts in %s, but someone pushed to the pull request "+
			"since afm last did, so afm did not merge into its older copy: %w", lane.Base, list(conflicts), err)
	}
	if err != nil {
		return github.PR{}, fmt.Errorf("merge %s into the branch: %w", lane.Base, err)
	}
	j.tip = merge.Tip
	// The merge is new code on the branch, so it is reviewed again; pushing
	// it makes CI run on the merge commit.
	if err := j.takeMerge(ctx, merge, 1, true); err != nil {
		return github.PR{}, err
	}
	if err := j.followBase(ctx, 1); err != nil {
		return github.PR{}, err
	}
	return j.pushMerge(ctx, fmt.Sprintf("The base branch moved and pull request %%s no longer merged cleanly (conflicts in %s). "+
		"afm merged %s into it with a merge commit, the review gate passed again, and CI runs on the new commit. "+
		"Approve and merge it once CI is green.", list(conflicts), lane.Base))
}

// followAgain is a retry's base update: the kept worktree holds a merge
// the base moved past, so it follows the base and pushes.
func (j *job) followAgain(ctx context.Context) (github.PR, error) {
	base := j.lane().Base
	if err := j.reopen(ctx); err != nil {
		return github.PR{}, fmt.Errorf("merge %s again into the kept work; recreate the worktree: %w", base, err)
	}
	if err := j.followBase(ctx, 0); err != nil {
		return github.PR{}, err
	}
	return j.pushMerge(ctx, fmt.Sprintf("The base branch %s kept moving while afm merged it into pull request %%s. "+
		"afm merged it again with a merge commit, the checks passed again, and CI runs on the new commit. "+
		"Approve and merge it once CI is green.", base))
}

// pushMerge pushes the merged branch and tells the owner, with the pull
// request's URL put into note.
func (j *job) pushMerge(ctx context.Context, note string) (github.PR, error) {
	pr, err := j.publish(ctx, "")
	if err != nil {
		return github.PR{}, err
	}
	j.comment(ctx, fmt.Sprintf(note, pr.URL))
	j.s.log.Info("base merged into pull request", "ticket", j.t.Key, "pr", pr.Number)
	return pr, nil
}

// takeMerge has the builder resolve a merge's conflicts, as only a merge
// with conflicts needs one, runs the review gate on it if review says so,
// and records it as the update's merge number n.
func (j *job) takeMerge(ctx context.Context, merge sandbox.Merge, n int, review bool) error {
	if len(merge.Conflicts) > 0 {
		if err := j.resolve(ctx, merge); err != nil {
			return err
		}
	}
	if review {
		if err := j.review(ctx); err != nil {
			return fmt.Errorf("review after merging %s: %w", j.lane().Base, err)
		}
	}
	j.s.baseMergeEvent(ctx, j.t.Key, BaseMerge{Merge: n, Base: merge.Base, Conflicts: merge.Conflicts, Files: merge.Files, Reviewed: review})
	return nil
}

// followBase runs the checks before the push, having fetched the base
// again: the merge is committed, nothing is in conflict and the branch's
// commit from before it is still in its history. The review gate's fix
// turns commit too, so a rewrite is caught here rather than as a refused
// push. A base that moved since is merged again, never rebased, and checked
// again, its merge reviewed again when it changed files, up to
// maxBaseMerges merges in one update; merges is how many it made so far.
func (j *job) followBase(ctx context.Context, merges int) error {
	s, lane := j.s, j.lane()
	for ; ; merges++ {
		head, err := lane.Bases.BaseHead(ctx)
		if err != nil {
			return fmt.Errorf("fetch %s again before the push: %w", lane.Base, err)
		}
		j.base = head
		err = j.checkMerged(ctx, j.tip)
		if !errors.Is(err, sandbox.ErrBaseNotMerged) {
			return err
		}
		if merges >= maxBaseMerges {
			return fmt.Errorf("%w: %s moved again after afm merged it %d times in this update, so afm did not push: %w",
				ErrBaseMoving, lane.Base, merges, err)
		}
		s.log.Info("base moved again before the push; merging it again", "ticket", j.t.Key, "base", head)
		merge, err := lane.Bases.MergeBaseAgain(ctx, j.sb, j.tip)
		if err != nil {
			return fmt.Errorf("merge %s again after it moved: %w", lane.Base, err)
		}
		changed := len(merge.Conflicts) > 0 || len(merge.Files) > 0
		if err := j.takeMerge(ctx, merge, merges+1, changed); err != nil {
			return err
		}
	}
}

// maxBaseMerges is how many times one base update merges the base.
const maxBaseMerges = 3

// ErrBaseMoving marks a base update stalled because the base kept moving
// past each merge: its retry merges the base again.
var ErrBaseMoving = errors.New("the base branch kept moving during the update")

// checkMerged checks, after the review gate, that the merge is still
// committed and the branch's commit from before it is still in its history.
func (j *job) checkMerged(ctx context.Context, tip string) error {
	lane := j.lane()
	left, err := lane.Bases.Unresolved(ctx, j.sb, tip)
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("files are in conflict again: %s", list(left))
	}
	if err != nil {
		return fmt.Errorf("after the review gate's fix turns on the merge of %s, the branch can no longer be pushed "+
			"to the pull request: %w", lane.Base, err)
	}
	return nil
}

// resolve has the builder resolve the merge's conflicts and commit it, in
// its own session or a new one, with a second turn for files it left. Files still in conflict, a merge left uncommitted, or a rebase in
// place of the merge are named in the error.
func (j *job) resolve(ctx context.Context, merge sandbox.Merge) error {
	return j.resolveLeft(ctx, merge, func(ctx context.Context) ([]string, error) {
		return j.lane().Bases.Unresolved(ctx, j.sb, merge.Tip)
	})
}

// resolveCaughtUp is resolve for a catch-up merge, which is checked
// against the base commit it merged rather than the base as last fetched.
func (j *job) resolveCaughtUp(ctx context.Context, merge sandbox.Merge) error {
	return j.resolveLeft(ctx, merge, func(ctx context.Context) ([]string, error) {
		return j.lane().Bases.Resolved(ctx, j.sb, merge)
	})
}

// resolveLeft is resolve, with unresolved listing what the builder left in
// conflict.
func (j *job) resolveLeft(ctx context.Context, merge sandbox.Merge, unresolved func(context.Context) ([]string, error)) error {
	lane := j.lane()
	fail := func(files []string, why error) error {
		// Kept for the run's pair record; the ticket is held for
		// the operator, never merged with conflict markers.
		j.s.recordEvent(ctx, j.t.Key, EventConflictsLeft, ConflictsLeft{Files: files})
		return fmt.Errorf("merging %s left conflicts the builder did not resolve in %s: %w", lane.Base, list(files), why)
	}
	prompt, files := resolvePrompt(lane.Base, merge.Conflicts), merge.Conflicts
	for turn := 1; ; turn++ {
		noSession := j.session == ""
		res, err := j.resolveTurn(ctx, prompt)
		if unanswered(err) {
			// What holds it is the wait, not the conflicts the builder had
			// yet to resolve.
			return fmt.Errorf("resolving the merge of %s: %w", lane.Base, err)
		}
		left, lerr := unresolved(ctx)
		if len(left) > 0 {
			files = left
		}
		switch {
		case err != nil && noSession:
			return fail(files, fmt.Errorf("no builder session to resume, and a new builder failed: %w", err))
		case err != nil:
			return fail(files, fmt.Errorf("builder failed: %w", err))
		case res.Report != nil && res.Report.Status != "done":
			return fail(files, fmt.Errorf("builder reported %s: %s", res.Report.Status, res.Report.Summary))
		case len(left) > 0 && turn < resolveTurns:
			j.s.log.Info("files still in conflict after the builder's turn; giving it another", "ticket", j.t.Key, "files", left)
			prompt = unmergedPrompt(lane.Base, left)
		case res.Report == nil:
			return fail(files, errors.New("builder ended with no afm-report block"))
		case len(left) > 0:
			return fail(left, errors.New("files are still in conflict after two resolve turns"))
		case lerr != nil:
			return fail(files, lerr)
		default:
			return nil
		}
	}
}

// resolveTurns is how many turns a builder gets to resolve one merge.
const resolveTurns = 2

// resolveTurn resumes the builder with prompt, or starts a new one in the
// ticket's worktree when there is no session to resume.
func (j *job) resolveTurn(ctx context.Context, prompt string) (runtime.Result, error) {
	if j.session != "" {
		return j.resumeAnswered(ctx, prompt)
	}
	j.readTicket(ctx)
	brief := builderBrief(j.sb, j.lane().CommitShape, nil, nil)
	if set, ok := j.checkSet(); ok {
		j.recordChecks(ctx, set)
		brief += checksBrief(set)
	}
	res, err := j.s.d.Builder.Start(ctx, runtime.Request{
		Dir: j.sb.Dir, Brief: brief + j.notes(), Args: j.builderArgs(ctx), Agent: runtime.BuilderFor(j.t.Key),
		Prompt: prompt + "\n\nThe ticket is already built on this branch, so only resolve the merge. " +
			"For what the branch intends:\n\n" + builderPrompt(j.t),
	})
	j.record(ctx, res)
	if err != nil {
		return res, err //nolint:wrapcheck // the caller says what the turn was for
	}
	return j.awaitAnswers(ctx, res, false)
}

// unmergedPrompt is the second resolve turn's, for the files the first left.
func unmergedPrompt(base string, left []string) string {
	return fmt.Sprintf("The merge of %s into your branch is not finished: git still lists these files as unmerged: %s. "+
		"Resolve each, leaving no conflict markers, git add it, make sure the tests pass, and commit the merge. "+
		"Keep it a merge commit: never rebase, reset or force push. End with your afm-report block.",
		base, list(left))
}

func resolvePrompt(base string, conflicts []string) string {
	return fmt.Sprintf("The base branch moved, so afm merged %s into your branch. The merge conflicts in: %s. "+
		"Resolve the conflicts so both sides' intent is kept, make sure the tests pass, and commit the merge. "+
		"Keep it a merge commit: never rebase, reset or force push. End with your afm-report block.",
		base, list(conflicts))
}

func list(files []string) string { return strings.Join(files, ", ") }
