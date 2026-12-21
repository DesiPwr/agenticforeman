package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Pins say which machine a person pinned a ticket to: an error
// wrapping store.ErrNotFound when none. *store.Store is one.
type Pins interface {
	TicketPin(ctx context.Context, key string) (store.Pin, error)
}

// PinnedPlacement is a Placement that can say whether one named machine may
// take a ticket now, by the same checks it places by (plan usage, free
// slots, the repo it is approved for, its versions): "" when it may, else
// why not. The scheduler asks it for a pinned ticket instead of placing it.
type PinnedPlacement interface {
	MayTake(ctx context.Context, t tracker.Ticket, room Room, machine string) (string, error)
}

// WaitPinned begins why a ticket waits while the machine it is pinned to
// cannot take it.
const WaitPinned = "waits for its pinned machine"

// pinWait is why a ticket pinned to machine waits.
func pinWait(machine, why string) string {
	return fmt.Sprintf("%s %s: %s", WaitPinned, machine, why)
}

// pinnedRoundBlock is fixBlock for a round on the open pull request of key,
// pinned to worker m: the round may start once m can take it,
// and goes there (onPinnedWorker); until then it waits, saying why and
// naming m. An empty m is a pin that could not be read, which waits too.
func (s *Scheduler) pinnedRoundBlock(ctx context.Context, l *loop, key, m string) (block, bool) {
	if m == "" {
		return block{why: WaitPinned + ": afm could not read which machine it is pinned to"}, false
	}
	t := l.waiting[key].t
	if t.Key == "" {
		t = tracker.Ticket{Key: key}
	}
	if why := s.cannotTake(ctx, l, t, s.room(ctx, l), m); why != "" {
		return block{why: pinWait(m, why)}, false
	}
	if l.roundOn == nil {
		l.roundOn = map[string]string{}
	}
	l.roundOn[key] = m
	return block{}, true
}

// onPinnedWorker hands a round on w's open pull request to the worker its
// ticket is pinned to, and returns how it ended; false when the ticket is
// pinned to no worker, and the conductor runs the round. The worker builds
// on the pull request's branch, told what the round asks as the conductor's
// builder would be, runs the checks and review gate, and pushes to the same
// pull request. round is read only for a pinned ticket, as it
// may read GitHub. ciRounds are the CI fix rounds the pull request
// has had once this round is done.
func (s *Scheduler) onPinnedWorker(ctx context.Context, w waitingPR, round func() string, ciRounds int) (result, bool) {
	return s.onPinnedWorkerMerging(ctx, w, round, ciRounds, false)
}

// onPinnedWorkerMerging is onPinnedWorker, with mergeBase set for a round
// whose worker merges the base into the branch before its builder runs
func (s *Scheduler) onPinnedWorkerMerging(ctx context.Context, w waitingPR, round func() string, ciRounds int, mergeBase bool) (result, bool) {
	m, ok := s.pinnedToWorker(ctx, w.t.Key)
	if !ok {
		return result{}, false
	}
	if m == "" || s.d.Workers == nil {
		err := fmt.Errorf("%s is pinned to a worker, but afm cannot hand this round to it in this run, so it builds nowhere else", w.t.Key)
		s.log.Warn("a round of a pinned ticket stalls", "ticket", w.t.Key, "err", err)
		s.save(ctx, store.Ticket{Key: w.t.Key, State: StateStalled, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
		return result{key: w.t.Key, t: w.t, err: err}, true
	}
	s.log.Info("a round on the open pull request goes to the worker the ticket is pinned to", "ticket", w.t.Key, "machine", m, "pr", w.pr)
	r := s.buildOnWorker(ctx, m, w.t, &carried{run: s.cfg.RunID, branch: w.sb.Branch, pr: w.pr, attempt: w.attempt, round: round(), mergeBase: mergeBase})
	r.ciRounds = ciRounds
	if r.pr != nil {
		r.attempt = max(w.attempt, 1)
	}
	return r, true
}

// rebuiltOnWorker ends a contract rebuild a pinned worker built, as the
// conductor's does: it stands only once the builder acknowledged every
// open contract pause, else the ticket stalls saying which are open, so
// the rebuild is not started again and again.
func (s *Scheduler) rebuiltOnWorker(ctx context.Context, w waitingPR, r result) result {
	err := r.err
	if err == nil && s.d.Surfaces != nil {
		open, perr := s.d.Surfaces.OpenPauses(ctx, s.cfg.RunID, w.t.Key)
		switch {
		case perr != nil:
			err = fmt.Errorf("check the contract pauses after adapting: %w", perr)
		case len(open) > 0:
			err = fmt.Errorf("the builder on the pinned worker finished without acknowledging the contract change: %s", hub.DescribeOpen(pauseMessages(open)))
		}
	}
	if err == nil {
		s.changeEvent(ctx, w.t.Key, EventContractChangeRebuilt, rebuiltBody{PR: r.pr.Number})
		return r
	}
	s.changeEvent(ctx, w.t.Key, EventContractChangeRebuildStopped, rebuiltBody{PR: w.pr, Reason: err.Error()})
	if r.err == nil {
		s.save(ctx, store.Ticket{Key: w.t.Key, State: StateStalled, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	}
	return result{key: w.t.Key, t: w.t, err: err}
}

// baseRoundPrompt is what a base update asks of a worker, which merges the
// base into the branch before its builder runs, as the conductor merges it
// before its builder resolves it.
func baseRoundPrompt(base string, conflicts []string) string {
	return fmt.Sprintf("The base branch %s moved, and this pull request no longer merged cleanly: it conflicted in %s. "+
		"afm merged %s into the branch before you began. Resolve any conflicts it left so both sides' intent is kept, "+
		"and make sure the tests pass; afm commits the merge as a merge commit. Never rebase, reset or force push.",
		base, list(conflicts), base)
}

// refusedPinned keeps a ticket its pinned worker refused off the conductor
// than build elsewhere as an unpinned ticket would. r is returned as it is
// for a ticket not pinned there.
func (s *Scheduler) refusedPinned(ctx context.Context, r result) result {
	if !s.keptOnPinned(ctx, r.key, r.refusedOn) {
		return r
	}
	err := fmt.Errorf("pinned to %s, which refused it, so afm builds it nowhere else: %w", r.refusedOn, r.err)
	s.log.Warn("the worker a ticket is pinned to refused it, so it stalls", "ticket", r.key, "machine", r.refusedOn, "err", r.err)
	// A round on an open pull request keeps the branch and pull request it
	// was on, so a resume builds on them again.
	stalled := store.Ticket{Key: r.key, State: StateStalled, Attempts: 1}
	if c := r.carried; c != nil {
		stalled.Branch, stalled.PR, stalled.Attempts = c.branch, c.pr, max(c.attempt, 1)
	}
	s.save(ctx, stalled)
	return result{key: r.key, t: r.t, err: err}
}

// keptOnPinned is whether key is pinned to machine, or to a worker afm
// cannot name, so a take-back from machine leaves it there to stall rather
// than move to the conductor (refusedPinned).
func (s *Scheduler) keptOnPinned(ctx context.Context, key, machine string) bool {
	m, ok := s.pinnedToWorker(ctx, key)
	return ok && (m == "" || m == machine)
}

// holdPinnedRetry holds for a person the retry of a stalled ticket pinned
// to a worker, and reports whether it did: afm retries a stall on the
// conductor, where a pinned ticket never builds. A resume builds
// it again on its machine.
func (s *Scheduler) holdPinnedRetry(ctx context.Context, l *loop, key string) bool {
	m, ok := s.pinnedToWorker(ctx, key)
	if !ok {
		return false
	}
	why := fmt.Sprintf("it is pinned to %s, and afm retries a stalled build on the conductor alone: "+
		"resume it to build it again on %s, or unpin it (afm resume %s --on any)", cmp.Or(m, "a worker"), cmp.Or(m, "that worker"), key)
	s.holdStall(ctx, l.retries[key], EventStallHeld, why)
	delete(l.retries, key)
	return true
}

// pinOf is key's pin, the zero pin when it has none. An error is a pin
// that could not be read, for which the ticket waits rather than risk
// building it elsewhere.
func (s *Scheduler) pinOf(ctx context.Context, key string) (store.Pin, error) {
	if s.d.Pins == nil {
		return store.Pin{}, nil
	}
	p, err := s.d.Pins.TicketPin(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return store.Pin{}, nil
	}
	if err != nil {
		return store.Pin{}, fmt.Errorf("read whether %s is pinned: %w", key, err)
	}
	return p, nil
}

// pinnedToConductor is whether key is pinned to the conductor, which a
// retry or a take-back then never moves it off.
func (s *Scheduler) pinnedToConductor(ctx context.Context, key string) bool {
	p, err := s.pinOf(ctx, key)
	return err == nil && p.Machine == Conductor
}

// conductorOverUsage is why a round of a ticket pinned to the conductor
// waits for plan usage, "" when the conductor is under the limit: a usage
// move never takes a pinned ticket's turn elsewhere.
func (s *Scheduler) conductorOverUsage(ctx context.Context, l *loop, key string) string {
	w, ok := l.waiting[key]
	ur, reads := s.placement().(UsageReader)
	if !ok || !reads {
		return ""
	}
	pu, err := ur.PlanUsage(ctx, w.t)
	if err != nil {
		s.log.Warn("read the conductor's plan usage for a pinned ticket's next turn", "ticket", key, "err", err)
		return ""
	}
	at, ok := pu.of(Conductor)
	if !ok || at < pu.Limit {
		return ""
	}
	return pinWait(Conductor, fmt.Sprintf("its %s plan usage is at or over the %s limit", percent(at), percent(pu.Limit)))
}

// pinnedToWorker is the worker key is pinned to, "" when it is pinned to
// none (or to the conductor). A pin that cannot be read counts as one, so
// nothing runs it on the conductor by mistake; it names no machine then.
func (s *Scheduler) pinnedToWorker(ctx context.Context, key string) (string, bool) {
	p, err := s.pinOf(ctx, key)
	if err != nil {
		s.log.Warn("could not read whether a ticket is pinned, so it waits", "ticket", key, "err", err)
		return "", true
	}
	return p.Machine, p.Machine != "" && p.Machine != Conductor
}

// whereNow decides where t builds now: on its pinned machine, waiting when
// that machine cannot take it, or wherever placement chooses. wait is ""
// when it starts, WaitBuilder when placement found no room, or why it waits
// for its pinned machine.
func (s *Scheduler) whereNow(ctx context.Context, l *loop, t tracker.Ticket) (Place, string, string) {
	pin, err := s.pinOf(ctx, t.Key)
	if err != nil {
		s.log.Warn("could not read whether a ticket is pinned, so it waits", "ticket", t.Key, "err", err)
		return Place{}, "", WaitPinned + ": afm could not read which machine it is pinned to"
	}
	if pin.Machine != "" {
		return s.wherePinned(ctx, l, t, pin)
	}
	p, worker, ok := s.where(ctx, l, t)
	if !ok {
		return Place{}, "", WaitBuilder
	}
	return p, worker, ""
}

// wherePinned places t on the machine pin names, or says why it waits for
// it: placement never moves a pinned ticket elsewhere.
func (s *Scheduler) wherePinned(ctx context.Context, l *loop, t tracker.Ticket, pin store.Pin) (Place, string, string) {
	m := pin.Machine
	room := s.room(ctx, l)
	if why := s.cannotTake(ctx, l, t, room, m); why != "" {
		if l.waits[t.Key] != pinWait(m, why) {
			s.log.Info("pinned ticket waits for its machine", "ticket", t.Key, "machine", m, "why", why)
		}
		return Place{}, "", pinWait(m, why)
	}
	p := Place{Machine: m, Why: fmt.Sprintf("%s builds it: %s pinned it there", m, cmp.Or(pin.By, "a person"))}
	if m == Conductor {
		return p, "", ""
	}
	return p, m, ""
}

// cannotTake is why machine cannot take t now, "" when it can.
func (s *Scheduler) cannotTake(ctx context.Context, l *loop, t tracker.Ticket, room Room, machine string) string {
	if pp, ok := s.placement().(PinnedPlacement); ok {
		why, err := pp.MayTake(ctx, t, room, machine)
		if err != nil {
			return "afm could not tell whether it can take the ticket: " + err.Error()
		}
		if why != "" {
			return why
		}
	}
	if machine == Conductor {
		if room.ConductorFree <= 0 {
			return "every builder on it is busy"
		}
		return ""
	}
	switch {
	case s.d.Workers == nil:
		// Through Remote alone the conductor would run its checks and
		// review, and a pinned ticket builds every turn on its machine.
		return "this run cannot build a whole ticket on a worker machine"
	case !room.WorkerOnline[machine]:
		return "it is not online, or not approved for this run's repo"
	case room.WorkerFree[machine] <= 0:
		return "it has no free slot"
	}
	return s.leftOnConductor(ctx, l, t.Key, machine)
}

// MayTake scores t's candidates in the room and says why machine is ruled
// out, "" when it may build t; one not among them is not online.
func (s Scored) MayTake(ctx context.Context, t tracker.Ticket, room Room, machine string) (string, error) {
	need, cands, err := s.Machines.Candidates(ctx, t)
	if err != nil {
		return "", fmt.Errorf("weigh %s for %s: %w", machine, t.Key, err)
	}
	now := s.now()
	for _, c := range withRoom(cands, room) {
		if c.Machine == machine {
			return ruledOut(now, need, c), nil
		}
	}
	return "it is not online", nil
}
