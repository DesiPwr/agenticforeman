package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ErrTracker marks a stall the tracker caused: no builder can fix it.
var ErrTracker = errors.New("the tracker failed")

// Events a stall writes to the run's stream, each about a ticket. The body
// is a stallBody.
const (
	EventStalled    = "stalled"     // the ticket stalled, with why and where its work is
	EventStallAsked = "stall_asked" // put to the architect
	EventStallRetry = "stall_retry" // a new builder starts from the recovery ref
	EventStallSplit = "stall_split" // the architect filed its parts; the ticket is held
	EventStallHeld  = "stall_held"  // held for a person
	// EventStallRerouted: its work belongs in a repo the run does not
	// hold; it left the run for a run on that repo.
	EventStallRerouted = "stall_rerouted"
)

// StallEventKinds are every stall event kind, for reading a ticket's stall
// history.
var StallEventKinds = []string{EventStalled, EventStallAsked, EventStallRetry, EventStallSplit, EventStallHeld, EventStallRerouted}

// Where a ticket's last stall stands, as StallState reports it.
const (
	StallStalled  = "stalled"
	StallDeciding = "deciding"
	StallRetried  = "retried"
	StallSplit    = "split"
	StallHeld     = "held"
	StallRerouted = "rerouted"
)

var stallStates = map[string]string{
	EventStalled: StallStalled, EventStallAsked: StallDeciding, EventStallRetry: StallRetried,
	EventStallSplit: StallSplit, EventStallHeld: StallHeld, EventStallRerouted: StallRerouted,
}

// stallBody is a stall event's body. Reason is why it stalled; Decision is
// why it was retried, split or held.
type stallBody struct {
	Reason   string `json:"reason,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Kept     string `json:"kept,omitempty"`
	Changed  string `json:"changed,omitempty"`
	PR       int    `json:"pr,omitempty"`
	Attempt  int    `json:"attempt,omitempty"`
	Decision string `json:"decision,omitempty"`
	// Kind is what held it, one of the Hold kinds, read from the cause
	// when it stalled.
	Kind string `json:"kind,omitempty"`
	// Label says whether it is a setup or a code stall, what to fix and
	// who owns it.
	Label StallLabel `json:"label,omitzero"`
	// Host is the host-side cause of a stall the build machine caused, and
	// HostRetry which of afm's own retries for it this plan a stall_retry
	// is.
	Host      string `json:"host,omitempty"`
	HostRetry int    `json:"host_retry,omitempty"`
}

// StallState reads a ticket's stall events, oldest first, and returns where
// its last stall stands and why: the decision's reason once there is one,
// else the stall's.
func StallState(evs []store.Event) (string, string) {
	state, why := "", ""
	for _, e := range evs {
		st, ok := stallStates[e.Kind]
		if !ok {
			continue
		}
		state = st
		var b stallBody
		if err := json.Unmarshal([]byte(e.Body), &b); err == nil {
			why = cmp.Or(b.Decision, b.Reason, why)
		}
	}
	return state, why
}

// stalled is a ticket whose build stalled, as kept for the architect and a
// retry. A base update's stall keeps its builder's session and the tip it
// started from, for a retry that merges the base again.
type stalled struct {
	t       tracker.Ticket
	sb      sandbox.Sandbox
	pr      int
	attempt int
	cause   error
	ref     string
	kept    string
	changed string
	session string
	tip     string
	// bounce is the QA bounce the stalled build took, if it took one, so
	// its retry builds on the same branch with the tester's comments.
	bounce *store.Resume
	// servers are the pack-named MCP servers its builder or gate reviewer
	// could not reach since its last stall: the operator's to turn on.
	servers []string
	// skips are the checks its review gate could not run, each with a
	// suggested gate_may_skip entry, when the operator may skip them all.
	skips []review.SkipSuggestion
	// host is the stall's host-side cause, when the build machine caused
	// it: afm retries it without using its one retry.
	host string
	// usage says plan usage refused its turn, at usageAt: it waits on
	// usage and goes on by itself, using no retry.
	usage   bool
	usageAt time.Time
	// reviewNext says the build was done and its review gate was refused
	// or never ran, so its next step is the review alone, shown
	// summary, its builder's.
	reviewNext bool
	summary    string
}

// baseMoving reports whether a stall is a base update's whose base kept
// moving: merging it again, not a new builder, is its retry.
func (st *stalled) baseMoving() bool {
	return st.tip != "" && st.pr != 0 && errors.Is(st.cause, ErrBaseMoving)
}

func (st *stalled) body() stallBody {
	kind := holdKind(st.cause)
	return stallBody{Reason: st.cause.Error(), Ref: st.ref, Kept: st.kept, Changed: st.changed, PR: st.pr, Attempt: st.attempt,
		Kind: kind, Label: ClassifyStall(kind, st.cause.Error()), Host: st.host}
}

// unfixable reports whether a stall's cause is one no builder can fix: a
// login failure, the usage cap, the tracker, a pack's prepare step, which
// fails before any builder starts, or a worker holding it for a person.
func unfixable(err error) bool {
	return errors.Is(err, runtime.ErrAuth) || errors.Is(err, runtime.ErrUsageCap) || errors.Is(err, ErrTracker) ||
		errors.Is(err, sandbox.ErrPrepare) || errors.Is(err, ErrHeldForPerson)
}

// onStall records a stall and decides who decides it: a cause no builder
// can fix, a stall after a retry in this run or an earlier one, or one that
// arrives while the run stops, is held at once; anything else waits for the
// architect. With no architect the ticket stays stalled for a person. A
// base that kept moving needs no decision: it is retried by merging it
// again, under the same one-retry rule.
func (s *Scheduler) onStall(ctx context.Context, l *loop, st *stalled) {
	key := st.t.Key
	if usageRefused(st.cause) && l.stopErr == nil {
		s.waitOnUsage(ctx, l, st)
		return
	}
	st.host = hostCause(st.cause)
	s.stallEvent(ctx, key, EventStalled, st.body())
	if repo, ok := s.otherRepo(st.t); ok {
		s.reroute(ctx, l, st, repo, fmt.Sprintf("its Repo: line names %s, which this run does not hold", repo))
		return
	}
	if s.holdOnServer(ctx, st) || s.holdOnGateSkip(ctx, st) {
		return
	}
	if st.host != "" {
		s.retryHost(ctx, l, st)
		return
	}
	if s.d.Architect == nil && !unfixable(st.cause) && !st.baseMoving() {
		return
	}
	if why, held := s.holdAtOnce(ctx, l, st); held {
		s.holdStall(ctx, st, EventStallHeld, why)
		return
	}
	if st.baseMoving() {
		s.retryByMerging(ctx, l, st)
		return
	}
	l.stalls[key] = st
}

// retryByMerging queues a stalled base update to merge the base again into
// its kept worktree, with its own builder, rather than start a new one: a
// new builder may not fetch or merge.
func (s *Scheduler) retryByMerging(ctx context.Context, l *loop, st *stalled) {
	key := st.t.Key
	l.retried[key] = true
	l.retries[key] = st
	b, base := st.body(), s.lane(key).Base
	b.Decision = fmt.Sprintf("the base branch %s kept moving during the update, so afm merges it again into the kept work", base)
	s.stallEvent(ctx, key, EventStallRetry, b)
	s.comment(ctx, key, fmt.Sprintf("afm is retrying this ticket by merging %s again into the kept work (%s), "+
		"not with a new builder.", base, st.kept))
}

// holdAtOnce says why a stall is held without asking the architect, if it
// is. A retry mark that cannot be read holds it too: asking could retry a
// ticket twice.
func (s *Scheduler) holdAtOnce(ctx context.Context, l *loop, st *stalled) (string, bool) {
	if unfixable(st.cause) {
		return "no builder can fix this: " + st.cause.Error(), true
	}
	if l.stopErr != nil {
		return stoppingReason(l.stopErr), true
	}
	if l.retried[st.t.Key] {
		return retryRule("it stalled again after a retry, and a ticket is retried once a plan", st.cause), true
	}
	retried, err := s.d.Store.TicketRetried(context.WithoutCancel(ctx), s.cfg.RunID, st.t.Key)
	if err != nil {
		return "afm could not read whether it was retried before, and a ticket is retried once a plan: " + err.Error(), true
	}
	if retried {
		return retryRule("it stalled again after a retry in an earlier run of this plan, and a ticket is retried once a plan", st.cause), true
	}
	return "", false
}

// retryRule is the once-a-plan retry rule's hold reason with the stall it
// held, which names the files and surfaces when the push check refused the
// branch for lack of a lease.
func retryRule(rule string, cause error) string {
	if cause == nil {
		return rule
	}
	return rule + "; it stalled on: " + cause.Error()
}

func stoppingReason(stop error) string {
	return "the run is stopping, so the architect will not decide this stall: " + stop.Error()
}

// holdUndecided holds every stall the run is ending without deciding, and
// every retry it is ending without starting, so none is left looking as if
// something will still happen to it.
func (s *Scheduler) holdUndecided(ctx context.Context, l *loop, stop error) {
	why := "the run ended"
	if stop != nil {
		why += ": " + stop.Error()
	}
	s.endClaimWaits(ctx, l, why)
	s.endRequestWaits(ctx, l, why)
	s.holdWaits(ctx, l)
	for _, key := range slices.Sorted(maps.Keys(l.stalls)) {
		s.holdStall(ctx, l.stalls[key], EventStallHeld, "the run stopped before the architect decided this stall ("+why+")")
		delete(l.stalls, key)
	}
	for _, key := range slices.Sorted(maps.Keys(l.retries)) {
		s.holdStall(ctx, l.retries[key], EventStallHeld, "the run stopped before the retry could start ("+why+")")
		delete(l.retries, key)
	}
}

// nextStall is the stall to put to the architect next, taken off the queue,
// in key order so runs are repeatable.
func (s *Scheduler) nextStall(ctx context.Context, l *loop) (request, bool) {
	if len(l.stalls) == 0 {
		return request{}, false
	}
	key := slices.Sorted(maps.Keys(l.stalls))[0]
	st := l.stalls[key]
	delete(l.stalls, key)
	s.stallEvent(ctx, key, EventStallAsked, stallBody{Attempt: st.attempt})
	ps := plan.Stall{Ticket: planTicket(l, key), Reason: st.cause.Error(), Ref: st.ref, Changed: st.changed}
	if ps.Ticket.Title == "" {
		ps.Ticket = plan.Ticket{Key: key, Title: st.t.Title, Description: st.t.Description}
	}
	// Read here, as the loop's goroutine; GitHub is read as the turn starts.
	blockers := s.blockersOf(key)
	return request{key: "stall " + key, what: key + " stalled",
		decide: func(ctx context.Context) (plan.Ruling, error) {
			ps.Blockers = s.blockerStates(ctx, key, blockers)
			return s.d.Architect.DecideStall(ctx, ps)
		},
		after: func(ctx context.Context, l *loop, r ruled) { s.stallRuled(ctx, l, st, r) }}, true
}

// stallRuled acts on the architect's decision. A turn that failed holds the
// ticket: nothing else would decide it.
func (s *Scheduler) stallRuled(ctx context.Context, l *loop, st *stalled, r ruled) {
	key := st.t.Key
	ru := r.ruled
	if s.leftMoved(ctx, l, key) {
		// Moved to a new plan's run while the architect decided.
		return
	}
	switch {
	case r.err != nil:
		s.holdStall(ctx, st, EventStallHeld, "the architect could not decide: "+r.err.Error())
	case ru.Decision == plan.StallRetry && l.stopErr != nil:
		s.holdStall(ctx, st, EventStallHeld, "the architect chose a retry, but "+stoppingReason(l.stopErr))
	case ru.Decision == plan.StallRetry:
		l.retried[key] = true
		l.retries[key] = st
		b := st.body()
		b.Decision = ru.Reason
		s.stallEvent(ctx, key, EventStallRetry, b)
		s.comment(ctx, key, fmt.Sprintf("afm's architect is retrying this ticket with a new builder: %s\n\nIt starts from the kept work: %s.", ru.Reason, st.kept))
	case ru.Decision == plan.StallSplit:
		s.holdStall(ctx, st, EventStallSplit, "the architect split it, filing its parts as ticket requests: "+ru.Reason)
	case ru.Decision == plan.StallElsewhere && ru.Repo != "":
		s.reroute(ctx, l, st, ru.Repo, "the architect found it belongs there: "+ru.Reason)
	default:
		s.holdStall(ctx, st, EventStallHeld, cmp.Or(ru.Reason, "the architect held it"))
	}
}

// holdStall holds a stalled ticket for a person, with why, and says so on
// the ticket.
func (s *Scheduler) holdStall(ctx context.Context, st *stalled, kind, why string) {
	ctx = context.WithoutCancel(ctx)
	key := st.t.Key
	b := st.body()
	b.Decision = why
	s.stallEvent(ctx, key, kind, b)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Branch: st.sb.Branch, PR: st.pr, Attempts: st.attempt})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket for a person: %s\n\nWork is kept: %s.%s", why, st.kept, labelText(b.Label)))
	s.log.Warn("stalled ticket held for a person", "ticket", key, "reason", why, "class", b.Label.Class)
}

// launchRetries starts the new builders the architect asked for, while
// builders are free, as a ready ticket would start. A retry left waiting
// for a free builder asks the scaler for another.
func (s *Scheduler) launchRetries(ctx context.Context, l *loop) {
	l.retryQueued = false
	if l.stopErr != nil {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(l.retries)) {
		// A fix round on an open pull request waiting for a builder goes
		// first.
		if s.conductorFreeForNew(l) == 0 {
			l.retryQueued = true
			return
		}
		if s.leftMoved(ctx, l, key) || s.conflictsWithBuilding(l, key) || s.hasBuilder(ctx, l, key) || !s.usageDue(l.retries[key]) {
			continue
		}
		if s.usageRetryElsewhere(ctx, l, key) {
			continue
		}
		if s.holdPinnedRetry(ctx, l, key) {
			continue
		}
		if !s.roomFor(ctx, l, key) {
			return
		}
		if !s.grantProduced(ctx, l, key) {
			s.roomUnused(l)
			continue
		}
		s.startRetry(ctx, l, key)
	}
}

// startRetry starts the retry of key that launchRetries found room for.
func (s *Scheduler) startRetry(ctx context.Context, l *loop, key string) {
	st := l.retries[key]
	delete(l.retries, key)
	delete(l.left, key)
	delete(l.awaiting, key)
	s.retryTakesQueued(ctx, l, key)
	l.inflight[key] = true
	// Stored as it starts, not when decided, so a retry the run stopped
	// before starting does not use up the ticket's one retry.
	s.markRetried(ctx, st)
	if st.usage {
		s.goOnAfterUsage(ctx, l, st)
		return
	}
	if st.baseMoving() {
		go func() { l.results <- s.mergeAgain(ctx, st) }()
		return
	}
	// Placed again, as a ready ticket is: the machine the first build
	// was placed on may since have gone offline or been paused.
	s.place(ctx, st.t)
	bctx := l.stoppable(ctx, key)
	l.movesInProgress(key)
	go func() { l.results <- s.build(bctx, st.t, st) }()
}

func (s *Scheduler) stallEvent(ctx context.Context, key, kind string, b stallBody) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record stall event", "ticket", key, "kind", kind, "err", err)
	}
}

func (s *Scheduler) comment(ctx context.Context, key, body string) {
	if err := s.d.Tracker.Comment(context.WithoutCancel(ctx), key, body); err != nil {
		s.log.Warn("comment", "ticket", key, "err", err)
	}
}

// retryBrief tells a retry's builder why the last one stalled and where its
// work is. With no recovery ref it says so, and why, rather than naming one.
func retryBrief(prev *stalled) string {
	if prev == nil {
		return ""
	}
	if prev.host != "" {
		return fmt.Sprintf(`
A build before you stalled on the build host, not on its code: %s. afm retries it with you, from the work it left in this worktree (%s).
Check the work against the criteria, finish what is left, and let the checks run again; there is nothing in the code to fix for that stall.
`, prev.host, prev.kept)
	}
	if prev.ref == "" {
		return fmt.Sprintf(`
A builder before you stalled on this ticket: %v
No recovery ref was made (%s), so start from what this worktree holds, fix what stopped it, and finish the ticket.
`, prev.cause, prev.kept)
	}
	return fmt.Sprintf(`
A builder before you stalled on this ticket: %v
Its work is in this worktree as it left it; the recovery ref %s holds the same. Start from it, fix what stopped it, and finish the ticket.
`, prev.cause, prev.ref)
}
