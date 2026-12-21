package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// claimWait is a ticket whose builder ended its turn while a claim waits
// for the ticket holding its surface alone. It keeps its worktree, session
// and leases, and frees its builder until afm grants the claim.
type claimWait struct {
	t       tracker.Ticket
	sb      sandbox.Sandbox
	session string
	pr      int
	attempt int
	waits   []store.LeaseWait
	noted   string // why it waits, as last recorded on the ticket
}

// waitingError ends a builder's turns while one of its claims waits.
type waitingError struct{ waits []store.LeaseWait }

func (e *waitingError) Error() string { return describeWaits(e.waits) }

// describeWaits is why a ticket waits, as the status and the inbox say it:
// "waits for <surface>, held by <ticket>".
func describeWaits(ws []store.LeaseWait) string {
	parts := make([]string, len(ws))
	for i, w := range ws {
		parts[i] = fmt.Sprintf("%s%s%s%s", leaseWaitsFor, w.Surface, leaseHeldBy, w.Holder)
	}
	return strings.Join(parts, "; ")
}

const (
	leaseWaitsFor = "waits for "
	leaseHeldBy   = ", held by "
)

// WaitsForLease reports whether a ticket's recorded wait is for a lease
// another ticket holds, as describeWaits says it.
func WaitsForLease(waits string) bool {
	rest, ok := strings.CutPrefix(waits, leaseWaitsFor)
	return ok && strings.Contains(rest, leaseHeldBy)
}

// claimsRuled waits on the rulings of the claims a builder left open when
// it reported other than done: a builder that reported blocked
// on a claim not yet ruled, so afm held it for a person, and nothing resumed
// it once the holder merged. A claim kept waiting for another
// ticket pauses the build with a waitingError; a granted one resumes the
// builder with it. A claim refused, or not ruled in time, leaves the report
// to be judged as it is.
func (j *job) claimsRuled(ctx context.Context, res runtime.Result) (runtime.Result, error) {
	if res.Report == nil || res.Report.Status == "done" {
		return res, nil
	}
	open := slices.DeleteFunc(j.openAsks(ctx), func(a Ask) bool { return !a.claim })
	if len(open) == 0 {
		return res, nil
	}
	answers, err := j.waitAnswers(ctx, open, true)
	var w *waitingError
	switch {
	case errors.As(err, &w):
		return res, err
	case err != nil:
		// Not ruled in time, or the run stopped: the report stands.
		j.s.log.Info("claim not ruled; judging the report as it is", "ticket", j.t.Key, "err", err)
		return res, nil //nolint:nilerr // the report, not the wait, decides the ticket
	case !slices.ContainsFunc(answers, func(a Ask) bool { return a.granted }):
		return res, nil
	}
	if res, err = j.resume(ctx, answersPrompt(answers)); err != nil {
		return res, fmt.Errorf("builder failed: %w", err)
	}
	return res, nil
}

// noteWaits records on the ticket why it waits, when that changed.
func (s *Scheduler) noteWaits(ctx context.Context, key string, w *claimWait) {
	why := describeWaits(w.waits)
	if why == w.noted {
		return
	}
	w.noted = why
	if err := s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), s.cfg.RunID, key, why); err != nil {
		s.log.Warn("record why the ticket waits", "ticket", key, "err", err)
	}
}

// claimWaits are the ticket's claims kept waiting. A store that cannot be
// read reports none, so the turn is judged by its report as before. It is
// read even after a cancel, so the run's end refuses the claims it finds.
func (j *job) claimWaits(ctx context.Context) []store.LeaseWait {
	if j.s.d.Surfaces == nil || j.session == "" {
		return nil
	}
	waits, err := j.s.d.Surfaces.WaitingLeases(context.WithoutCancel(ctx), j.s.cfg.RunID)
	if err != nil {
		j.s.log.Warn("read waiting claims", "ticket", j.t.Key, "err", err)
		return nil
	}
	return slices.DeleteFunc(waits, func(w store.LeaseWait) bool { return w.Ticket != j.t.Key })
}

// waitResult is the result of a build that stopped for a waiting claim.
func (j *job) waitResult(w *waitingError) result {
	j.s.log.Info("waits for a claim", "ticket", j.t.Key, "waits", describeWaits(w.waits))
	return result{key: j.t.Key, t: j.t, sb: j.sb, session: j.session, attempt: j.attempts(), wait: w.waits, waitPR: j.pr}
}

// grantWaiting grants each waiting ticket's claims whose holder let go,
// and resumes its builder once none waits, while builders are free.
func (s *Scheduler) grantWaiting(ctx context.Context, l *loop) {
	for _, key := range slices.Sorted(maps.Keys(l.claimWaits)) {
		if l.stopErr != nil || s.conductorFull(l) {
			return
		}
		if _, busy := s.builderBusy(ctx, l, key); busy {
			continue
		}
		w := l.claimWaits[key]
		granted, held := s.grantClaims(ctx, w)
		w.waits = held
		if len(held) > 0 {
			s.noteWaits(ctx, key, w)
			continue
		}
		delete(l.claimWaits, key)
		l.inflight[key] = true
		rctx := l.stoppableRound(ctx, key)
		go func() { l.results <- s.resumeWaiting(rctx, w, granted) }()
	}
}

// grantClaims grants what it can of a waiting ticket's claims, and returns
// those granted and those still held by another ticket. A claim decided
// some other way since waits no more.
func (s *Scheduler) grantClaims(ctx context.Context, w *claimWait) (granted, held []store.LeaseWait) {
	for _, c := range w.waits {
		err := s.d.Surfaces.GrantWaitingLease(ctx, s.cfg.RunID, c.Request, fmt.Sprintf("granted once %s let go of it", c.Holder))
		switch {
		case err == nil:
			s.log.Info("waiting claim granted", "ticket", w.t.Key, "surface", c.Surface, "after", c.Holder)
			granted = append(granted, c)
		case errors.Is(err, store.ErrLeaseHeld):
			held = append(held, c)
		case !errors.Is(err, store.ErrNotFound):
			s.log.Warn("grant a waiting claim", "ticket", w.t.Key, "surface", c.Surface, "err", err)
			held = append(held, c)
		}
	}
	return granted, held
}

// resumeWaiting resumes the waiting ticket's own session, told its claims
// are granted, and carries the build on to its pull request.
func (s *Scheduler) resumeWaiting(ctx context.Context, w *claimWait, granted []store.LeaseWait) result {
	j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
	pr, err := j.carryOn(ctx, grantedPrompt(granted))
	return j.result(ctx, pr, err)
}

func (j *job) carryOn(ctx context.Context, prompt string) (github.PR, error) {
	j.saveState(ctx, StateBuilding, j.pr)
	res, err := j.resume(ctx, prompt)
	rep, err := j.turnsEnded(ctx, res, err)
	if err != nil {
		return github.PR{}, err
	}
	j.summary = rep.Summary
	if err := j.review(ctx); err != nil {
		return github.PR{}, err
	}
	return j.publish(ctx, j.summary)
}

func grantedPrompt(granted []store.LeaseWait) string {
	var b strings.Builder
	for _, g := range granted {
		fmt.Fprintf(&b, "Your claim on %s (request %d) is granted now: %s let go of it.\n", g.Surface, g.Request, g.Holder)
	}
	if len(granted) == 0 {
		b.WriteString("Your claims no longer wait; read your inbox for how they were decided.\n")
	}
	b.WriteString("Your work is in this worktree as you left it. Carry on with the ticket, commit, and end with your afm-report block.")
	return b.String()
}

// endClaimWaits interrupts the tickets still waiting when the run ends:
// their claims are refused, their work kept, and they go back to ready so
// a later run picks them up.
func (s *Scheduler) endClaimWaits(ctx context.Context, l *loop, why string) {
	ctx = context.WithoutCancel(ctx)
	for _, key := range slices.Sorted(maps.Keys(l.claimWaits)) {
		w := l.claimWaits[key]
		delete(l.claimWaits, key)
		for _, c := range w.waits {
			reason := fmt.Sprintf("the run ended before %s let go of %s (%s)", c.Holder, c.Surface, why)
			if err := s.d.Surfaces.SetLeaseState(ctx, s.cfg.RunID, c.Request, store.LeaseRefused, reason); err != nil {
				s.log.Warn("refuse a waiting claim", "ticket", key, "err", err)
			}
		}
		j := &job{s: s, t: w.t, sb: w.sb, session: w.session, pr: w.pr, attempt: w.attempt}
		j.interrupt(ctx, fmt.Errorf("the run ended while it %w", &waitingError{waits: w.waits}))
		s.endLeases(ctx, key)
	}
}
