package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A repo with no CI workflow never reports a check, so its pull requests
// waited in ci_pending until a person merged them, with no word on why.
// After defaultCINoChecksGrace with none, afm records ci_none
// and treats CI as passed if the pack or project allows a repo without CI,
// else holds the ticket.
const defaultCINoChecksGrace = 10 * time.Minute

// EventCINone is written once a head has had no check at all for the grace
// period; its body's Reason says so and Allowed whether CI then passed.
const EventCINone = "ci_none"

// CINone is CIState's word for a pull request whose repo reports no checks.
const CINone = "none"

// CINoChecksWaiting begins what a ticket waits for while its head has no
// check yet; the minutes waited follow.
const CINoChecksWaiting = "waiting for CI: no checks reported yet"

// CINoChecksHold is why a ticket is held when its repo reports no checks
// and the pack or project does not allow a repo without CI.
const CINoChecksHold = "the repo reports no checks: none appeared on the pull request within the grace period, " +
	"and the pack or project does not allow a repo without CI"

func (s *Scheduler) ciNoChecksGrace() time.Duration {
	if s.cfg.CINoChecksGrace > 0 {
		return s.cfg.CINoChecksGrace
	}
	return defaultCINoChecksGrace
}

// noChecks reports whether st has no check that counts, reported or
// required by the branch rules.
func noChecks(st github.CIStatus) bool { return st.Reported == 0 && len(st.Pending) == 0 }

// noChecksWaiting is what a ticket waits for after waited with no check.
func noChecksWaiting(waited time.Duration) string {
	return fmt.Sprintf("%s (%d min)", CINoChecksWaiting, int(max(waited, 0).Minutes()))
}

// ciNoChecks waits on a head with no check at all: the ticket says how long
// it has waited, minute by minute, until a check appears or the grace ends.
func (s *Scheduler) ciNoChecks(ctx context.Context, l *loop, key string, st github.CIStatus) {
	now := s.cfg.Clock()
	w := l.waiting[key]
	if w.ci.none {
		// Decided, and allowed: a held ticket is no longer waited on.
		s.ciPassed(ctx, l, key, st)
		return
	}
	if w.ci.noneSince.IsZero() {
		w.ci.noneSince = now
		l.waiting[key] = w
	}
	s.ciSay(ctx, l, key, EventCIPending, ciBody{NoChecks: true, Results: ciResults(st)})
	waited := now.Sub(w.ci.noneSince)
	if waited < s.ciNoChecksGrace() {
		s.noChecksWaits(ctx, l, key, noChecksWaiting(waited))
		return
	}
	reason := fmt.Sprintf("no check was reported on %s in %d min, so the repo reports no checks", st.HeadSHA, int(waited.Minutes()))
	s.ciEvent(ctx, key, EventCINone, ciBody{PR: w.pr, Head: st.HeadSHA, Rules: w.ci.rules, Reason: reason, Allowed: s.cfg.CINoChecksAllowed})
	if s.cfg.CINoChecksAllowed {
		w = l.waiting[key]
		w.ci.none = true
		l.waiting[key] = w
		s.noChecksWaits(ctx, l, key, "")
		s.ciPassed(ctx, l, key, st)
		return
	}
	s.holdNoChecks(ctx, l, key, reason)
}

// noChecksWaits records what the ticket waits for when it changed, so the
// status and ticket page say it without a write every poll.
func (s *Scheduler) noChecksWaits(ctx context.Context, l *loop, key, why string) {
	w := l.waiting[key]
	if w.ci.noneWaits == why {
		return
	}
	w.ci.noneWaits = why
	l.waiting[key] = w
	if err := s.d.Store.SetTicketWaits(context.WithoutCancel(ctx), s.cfg.RunID, key, why); err != nil {
		s.log.Warn("record that CI has reported no checks yet", "ticket", key, "err", err)
	}
}

// holdNoChecks holds a ticket whose repo reports no checks for a person,
// who merges it or adds CI; its pull request is no longer waited on.
func (s *Scheduler) holdNoChecks(ctx context.Context, l *loop, key, reason string) {
	ctx = context.WithoutCancel(ctx)
	w := l.waiting[key]
	delete(l.waiting, key)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: CINoChecksHold, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket: %s.\n\nCI does not pass on its own here: %s. "+
		"Merge it yourself, or allow a repo without CI in the pack or project.", CINoChecksHold, reason))
	s.log.Warn("the repo reports no checks; held", "ticket", key, "pr", w.pr, "reason", reason)
}

// CIWaiting reads a ticket's CI events, oldest first, and says how long its
// pull request has waited with no check reported, as of now: empty unless
// its last verdict is that wait.
func CIWaiting(evs []store.Event, now time.Time) string {
	for _, e := range slices.Backward(evs) {
		if _, ok := ciStates[e.Kind]; !ok {
			continue
		}
		var b ciBody
		if e.Kind != EventCIPending || json.Unmarshal([]byte(e.Body), &b) != nil || !b.NoChecks {
			return ""
		}
		return noChecksWaiting(now.Sub(e.CreatedAt))
	}
	return ""
}
