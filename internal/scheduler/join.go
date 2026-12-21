package scheduler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Events of tickets joining a run after planning. A person adds a
// ticket by hand with a ticket_added event on the run, whose body names
// them; each ticket that joins, from the epic or by hand, gets a
// ticket_joined event saying why.
const (
	EventTicketAdded  = "ticket_added"
	EventTicketJoined = "ticket_joined"
)

// requestAdder is how a ticket filed from an applied ticket request is
// recorded as added to the run, followed by the request's decision.
const requestAdder = "afm, from ticket request decision "

// addedText says who added a ticket to the run: a person, or afm filing a
// ticket request.
func addedText(by string) string {
	if id, ok := strings.CutPrefix(by, requestAdder); ok {
		return "filed by afm from ticket request decision " + id
	}
	return "added by hand by " + by
}

// NotJoiningWaits is why a ticket added to the run by by waits outside
// it: why, the reason it cannot join yet.
func NotJoiningWaits(by, why string) string {
	return addedText(by) + ", but does not join: " + why
}

// WaitJoining is why a ticket waits while the architect places it in the
// plan.
const WaitJoining = "joins the run: the architect places it in the plan"

// Joiner places a ticket that joins the run after planning in the run's
// plan, as the architect places any: its repo, surfaces and build order.
// dependsOn are its unfinished blockers, and open the run's tickets whose
// pull request is open as it joins: it goes after them. A ticket
// the plan left out at planning is refused.
type Joiner interface {
	Join(ctx context.Context, t tracker.Ticket, dependsOn, open []string) (Joined, error)
}

// Joined is the plan with a joined ticket placed in it, or held for a
// person, and the repo it is built in, empty for the run's own.
type Joined struct {
	Plan Plan
	Repo string
}

// joinResult is a join that ended.
type joinResult struct {
	key, why string
	adder    string // who added it, when added rather than filed under the epic
	byHand   bool
	joined   Joined
	err      error
}

// planNow is the run's plan as it stands: tickets joining change it while
// builds read it.
func (s *Scheduler) planNow() Plan {
	s.planMu.RLock()
	defer s.planMu.RUnlock()
	return s.d.Plan
}

// repoOf is the repo the plan builds key in, empty for the run's own.
func (s *Scheduler) repoOf(key string) string {
	s.planMu.RLock()
	defer s.planMu.RUnlock()
	return s.cfg.TicketRepos[key]
}

// setPlan takes the plan with key joined, built in repo.
func (s *Scheduler) setPlan(p Plan, key, repo string) {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	s.d.Plan = p
	if repo != "" {
		repos := maps.Clone(s.cfg.TicketRepos)
		if repos == nil {
			repos = map[string]string{}
		}
		repos[key] = repo
		s.cfg.TicketRepos = repos
	}
}

// addedByHand are the tickets people added to the run, with who added each.
func (s *Scheduler) addedByHand(ctx context.Context) map[string]string {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, EventTicketAdded)
	if err != nil {
		s.log.Warn("read the tickets added to the run by hand", "err", err)
		return nil
	}
	out := map[string]string{}
	for _, e := range evs {
		// The first adder names it: adding it again, as a person may
		// after afm filed it, does not change who brought it in.
		if _, ok := out[e.Subject]; !ok {
			out[e.Subject] = e.Body
		}
	}
	return out
}

// withAdded is set with the tickets added by hand listed too, which the
// run's query may not list: they can be outside its epic. It also returns
// why each added ticket the tracker does not list as ready or blocked
// cannot join: held, not in the ready state, or not listed at all.
func (s *Scheduler) withAdded(ctx context.Context, set tracker.ReadySet, added map[string]string) (tracker.ReadySet, map[string]string) {
	if len(added) == 0 {
		return set, nil
	}
	q := tracker.Query{Team: s.cfg.Query.Team, State: s.cfg.Query.State, Keys: slices.Sorted(maps.Keys(added))}
	more, err := s.d.Tracker.ListReady(ctx, q)
	if err != nil {
		s.log.Warn("list the tickets added to the run by hand", "err", err)
		return set, nil
	}
	listed := merged(&set, more)
	return set, notListed(added, listed, more, s.cfg.Query.State)
}

// merged adds to set the ready and blocked tickets of more it does not
// list, and returns every key set lists as ready or blocked.
func merged(set *tracker.ReadySet, more tracker.ReadySet) map[string]bool {
	listed := map[string]bool{}
	for _, t := range set.Ready {
		listed[t.Key] = true
	}
	for _, b := range set.Blocked {
		listed[b.Key] = true
	}
	for _, t := range more.Ready {
		if !listed[t.Key] {
			set.Ready = append(set.Ready, t)
			listed[t.Key] = true
		}
	}
	for _, b := range more.Blocked {
		if !listed[b.Key] {
			set.Blocked = append(set.Blocked, b)
			listed[b.Key] = true
		}
	}
	return listed
}

// notListed is why each added ticket not listed as ready or blocked cannot
// join: the tracker's reason when it holds or left it out, or that it does
// not list it in state at all.
func notListed(added map[string]string, listed map[string]bool, more tracker.ReadySet, state string) map[string]string {
	out := map[string]string{}
	for _, h := range slices.Concat(more.Held, more.LeftOut) {
		if _, ok := added[h.Key]; ok && !listed[h.Key] && out[h.Key] == "" {
			out[h.Key] = h.Reason
		}
	}
	for key := range added {
		if !listed[key] && out[key] == "" {
			out[key] = fmt.Sprintf("the tracker does not list it in %q", state)
		}
	}
	return out
}

// joinNew starts placing in the plan each listed ticket that joins the run:
// filed under its epic after planning, when the run takes its epic, or
// added by hand. Each is listed queued while the architect places it. An
// added ticket that cannot join is listed queued with why, out holding why
// for those the tracker does not list as ready or blocked.
func (s *Scheduler) joinNew(ctx context.Context, l *loop, set tracker.ReadySet, added, out map[string]string) {
	for _, t := range set.Ready {
		s.join(ctx, l, t, nil, added)
	}
	for _, b := range set.Blocked {
		s.join(ctx, l, b.Ticket, b.By, added)
	}
	for _, key := range slices.Sorted(maps.Keys(out)) {
		s.notJoining(ctx, l, key, added[key], out[key])
	}
}

func (s *Scheduler) join(ctx context.Context, l *loop, t tracker.Ticket, by []string, added map[string]string) {
	if s.keptOut(ctx, l, t.Key) {
		return
	}
	if adder, ok := added[t.Key]; ok {
		if why := s.addedRefused(t); why != "" {
			s.notJoining(ctx, l, t.Key, adder, why)
			return
		}
	}
	why, ok := s.joins(l, t, added)
	if !ok {
		return
	}
	// One whose Repo: line names a repo the run does not hold would be
	// built in the wrong repo: it stays out, in the ready state.
	if repo, other := s.otherRepo(t); other {
		s.otherRepoRefused(ctx, l, t.Key, added, repo)
		return
	}
	l.joining[t.Key] = true
	delete(l.refused, t.Key)
	// One the run had before, out of its plan or dropped from it, is a
	// new ticket to the run once it joins.
	delete(l.seen, t.Key)
	delete(l.dropped, t.Key)
	s.markQueued(ctx, l, t.Key, WaitJoining)
	s.log.Info("joins the run", "ticket", t.Key, "why", why)
	open := s.openPRs(ctx)
	_, byHand := added[t.Key]
	go func() {
		j, err := s.d.Joiner.Join(ctx, t, by, open)
		l.joins <- joinResult{key: t.Key, why: why, adder: added[t.Key], byHand: byHand, joined: j, err: err}
	}()
}

// otherRepoRefused keeps a ticket for repo, which the run does not hold,
// out of the run: an added one is listed queued saying which repo it
// needs, as any added ticket that cannot join is; one filed under the
// epic is logged once and not tried again in this start of the run.
func (s *Scheduler) otherRepoRefused(ctx context.Context, l *loop, key string, added map[string]string, repo string) {
	why := otherRepoWhy(repo, s.cfg.Repos, s.cfg.Query.State)
	if adder, ok := added[key]; ok {
		s.notJoining(ctx, l, key, adder, why)
		return
	}
	l.joinTried[key] = true
	s.log.Warn("a ticket filed under the epic does not join the run", "ticket", key, "why", why)
}

// addedRefused is why an added ticket the tracker lists cannot join the
// run, "" when nothing stops it.
func (s *Scheduler) addedRefused(t tracker.Ticket) string {
	p := s.planNow()
	switch {
	case p != nil && p.Planned(t.Key):
		return ""
	case isQuestion(t):
		return "it is a question for a person, not a ticket to build"
	case isPersonStep(t):
		return personStepWhy
	case s.d.Joiner == nil || p == nil:
		return "this run cannot place tickets that join it in its plan"
	}
	if why, held := p.Held(t.Key); held {
		return fmt.Sprintf("its plan holds it: %s; answer its question, or have the architect place it again with afm resume --replan %s", why, t.Key)
	}
	return ""
}

// notJoining lists an added ticket that cannot join as queued with why,
// logged once for each new reason, so afm status and the run's log say
// it, whether or not the run had it before (a ticket held and dropped
// was added again and nothing said why it did not join). One the plan builds, building or joining is left as it is.
func (s *Scheduler) notJoining(ctx context.Context, l *loop, key, adder, why string) {
	if p := s.planNow(); (p != nil && p.Planned(key)) || l.inflight[key] || l.joining[key] || s.keptOut(ctx, l, key) {
		return
	}
	l.refused[key] = true
	waits := NotJoiningWaits(adder, why)
	if l.waits[key] == waits {
		return
	}
	s.markQueued(ctx, l, key, waits)
	s.log.Warn("a ticket added to the run does not join it", "ticket", key, "why", why)
}

// openPRs are the run's tickets with a pull request not yet merged or
// closed. One that cannot be read is logged, and none counts open.
func (s *Scheduler) openPRs(ctx context.Context) []string {
	ts, err := s.d.Store.ListTickets(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the run's open pull requests for a ticket joining it", "err", err)
		return nil
	}
	var out []string
	for _, t := range ts {
		if t.PR != 0 && t.State != StateDone && t.State != StateClosed {
			out = append(out, t.Key)
		}
	}
	return out
}

// joins says whether t joins the run now, and why: not planned, held or
// already tried, and filed under the run's epic or added by hand.
func (s *Scheduler) joins(l *loop, t tracker.Ticket, added map[string]string) (string, bool) {
	p := s.planNow()
	if s.d.Joiner == nil || p == nil || l.joining[t.Key] || l.joinTried[t.Key] || isQuestion(t) || isPersonStep(t) || p.Planned(t.Key) {
		return "", false
	}
	if _, held := p.Held(t.Key); held {
		return "", false
	}
	if by, ok := added[t.Key]; ok {
		return "joined the run: " + addedText(by), true
	}
	if s.cfg.Epic == "" {
		return "", false
	}
	return fmt.Sprintf("joined the run: filed under %s after planning", s.cfg.Epic), true
}

// joined takes a join that ended: the plan with the ticket in it, recorded
// as an event, or the failure logged, leaving the ticket out of the plan
// as before. Either way it is not tried again in this start of the run.
func (s *Scheduler) joined(ctx context.Context, l *loop, j joinResult) {
	delete(l.joining, j.key)
	l.joinTried[j.key] = true
	if j.err != nil {
		s.log.Warn("a ticket could not join the run; it stays out of the plan", "ticket", j.key, "err", j.err)
		if j.byHand {
			s.notJoining(ctx, l, j.key, j.adder, j.err.Error())
		}
		return
	}
	s.setPlan(j.joined.Plan, j.key, j.joined.Repo)
	s.appendEvent(ctx, store.Event{Kind: EventTicketJoined, Subject: j.key, Body: j.why})
	s.log.Info("joined the run", "ticket", j.key, "repo", j.joined.Repo)
}
