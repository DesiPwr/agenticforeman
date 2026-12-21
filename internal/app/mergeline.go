package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// turn is a pull request's place in its repo's merge line, where its run
// merges in order. inLine is false where pull requests merge in
// any order. ahead is how many open pull requests moving toward merge go
// before it, and next says it is its turn: only it is brought up to date,
// marked ready for review and asked for approval, so each is approved once
// rather than again after every merge before it. out says why it stepped
// out of the line itself, and on which stepped-out ticket it waits for and
// why. red is a pull request out of the line because its CI
// failed: it is judged on its own, so it is brought up to date and can go
// green again, which puts it back in the line. cycle says why it goes
// first of a contract cycle. circular says on is a circular
// wait, which only a person can break.
type turn struct {
	inLine   bool
	next     bool
	ahead    int
	out      string
	on       string
	red      bool
	cycle    string
	circular bool
}

// waits is whether the pull request waits its turn.
func (t turn) waits() bool { return t.inLine && !t.next && !t.red }

// String is the turn as the inbox and Ready to merge say it.
func (t turn) String() string {
	switch {
	case !t.inLine:
		return ""
	case t.out != "":
		return "stepped out of the merge line: " + t.out
	case t.next && t.cycle != "":
		return "next in line: " + t.cycle
	case t.next:
		return "next in line"
	case t.circular:
		return t.on
	case t.on != "":
		return "waits on " + t.on
	}
	return fmt.Sprintf("waits its turn to merge (%d ahead)", t.ahead)
}

// EventLineWaitCycle is the event of a pull request that goes before a
// ticket that stepped out of the merge line waiting on it, directly or
// through others, said once per pair.
const EventLineWaitCycle = "line_wait_cycle"

// EventLineWentAhead is the event, on a ticket that stepped out of the
// merge line for a person, of a later pull request that changes a file it
// does and went ahead of it, said once per pair.
const EventLineWentAhead = "line_went_ahead"

// endStates are the states of a ticket that left the line for good. A
// dropped ticket will never merge, so it holds nobody.
var endStates = []string{scheduler.StateDone, scheduler.StateClosed, scheduler.StateDropped}

// stepped is a ticket of the line that stepped out of it, why, and its
// pull request as GitHub has it; parked, as lineStep says.
type stepped struct {
	openPR
	why, pr string
	parked  bool
}

// mergeQueues is a repo that can say whether a base branch has a GitHub
// merge queue; a host that cannot is taken to have none.
type mergeQueues interface {
	MergeQueue(ctx context.Context, branch string) (bool, error)
}

// The server's GitHub reads merge queues; a change that loses it fails here
// rather than quietly turning every queue off.
var _ mergeQueues = (*github.Client)(nil)

// turnOf is o's turn in its repo's line; base is its pull request's base
// branch. Outside a line (merge order any, a repo with a merge queue, or a
// read that failed, which is logged) it is the zero turn, which waits on
// nothing, as afm did before lines.
func (b *backend) turnOf(ctx context.Context, o openPR, base string) turn {
	if b.mergeOrder(ctx, o.run) != pack.MergeInOrder || b.queued(ctx, o.repo(), base) {
		return turn{}
	}
	line, ls, err := b.mergeLine(ctx, o.repo())
	if err != nil {
		b.cfg.Log.Warn("read the merge line", "repo", o.repo(), "ticket", o.ticket.Key, "err", err)
		return turn{}
	}
	t := b.turnIn(ctx, line, ls, o.ticket.Key)
	if i := slices.IndexFunc(line, func(l openPR) bool { return l.ticket.Key == o.ticket.Key }); i >= 0 && t.out != "" && line[i].run.ID != o.run.ID {
		t.out = countedElsewhere(o, line[i], t.out)
	}
	return t
}

// mergeOrder is run r's merge order: its own, its project's, then its
// pack's. One that cannot be read is logged and taken as any.
func (b *backend) mergeOrder(ctx context.Context, r store.Run) string {
	set, err := b.reviewSettings(ctx, r)
	if err != nil {
		b.cfg.Log.Warn("read the run's merge order", "run", r.ID, "err", err)
		return pack.MergeAny
	}
	return cmp.Or(set.MergeOrder, pack.MergeAny)
}

// queued is whether repo's base has a merge queue, which keeps its pull
// requests in order itself, so in_order is treated as any there. It is
// logged once per base.
func (b *backend) queued(ctx context.Context, repo, base string) bool {
	if base == "" {
		return false
	}
	prs, err := b.cfg.PRs(repo)
	if err != nil {
		return false
	}
	q, ok := prs.(mergeQueues)
	if !ok {
		return false
	}
	has, err := q.MergeQueue(ctx, base)
	if err != nil {
		b.cfg.Log.Warn("read whether the base has a merge queue", "repo", repo, "base", base, "err", err)
		return false
	}
	if _, told := b.queueTold.LoadOrStore(strings.ToLower(repo)+"@"+base, true); has && !told {
		b.cfg.Log.Info("the base has a merge queue: afm uses it and treats merge_order in_order as any", "repo", repo, "base", base)
	}
	return has
}

// mergeLine is repo's line: the tickets not yet merged or closed of runs
// that merge in order, with or without a pull request, in build order
// (older runs first, then each plan's order), with every ticket's newest
// state by key and where its pull request is. A ticket counts in its
// newest run, but one a run merged counts as merged, whatever a newer run
// has of it without a pull request (see lineStatesOf).
func (b *backend) mergeLine(ctx context.Context, repo string) ([]openPR, lineStates, error) {
	runs, rows, err := b.runRows(ctx)
	if err != nil {
		return nil, lineStates{}, err
	}
	ls := lineStatesOf(runs, rows)
	seen := map[string]bool{}
	var line []openPR
	for i, r := range runs {
		mine := inLine(r, rows[i], repo, ls.state, seen)
		if len(mine) == 0 || b.mergeOrder(ctx, r) != pack.MergeInOrder {
			continue
		}
		p, err := b.approvedPlan(ctx, r.ID)
		if err != nil {
			return nil, lineStates{}, err
		}
		for _, t := range mine {
			line = append(line, openPR{run: r, ticket: t, plan: p})
		}
	}
	slices.SortStableFunc(line, func(a, c openPR) int {
		return cmp.Or(cmp.Compare(a.run.ID, c.run.ID), cmp.Compare(planPlace(a), planPlace(c)), strings.Compare(a.ticket.Key, c.ticket.Key))
	})
	return producersFirst(line), ls, nil
}

// producers are the tickets o must merge after, as afm merge's order check
// reads its plan: the producers of the surfaces it uses, then its blockers.
func producers(o openPR) []merge.Producer {
	if o.plan == nil {
		return nil
	}
	return merge.PlanProducers(*o.plan)(o.ticket.Key)
}

// producersFirst is line in build order, but with each ticket's producers
// in the line moved up just ahead of it: a build order may put a consumer
// of a frozen contract before its producer, and afm merge refuses the
// consumer until the producer merged. Tickets that must merge
// after each other keep their build order; of a contract cycle, turnIn
// lets one green on the current base go first.
func producersFirst(line []openPR) []openPR {
	byKey := map[string]openPR{}
	for _, o := range line {
		byKey[o.ticket.Key] = o
	}
	inLine := lineProducers(line)
	placed := map[string]bool{}
	out := make([]openPR, 0, len(line))
	var place func(o openPR)
	place = func(o openPR) {
		if placed[o.ticket.Key] {
			return
		}
		// Marked first, so producers that use each other end the walk.
		placed[o.ticket.Key] = true
		for _, p := range producers(o) {
			if po, ok := byKey[p.Key]; ok && !merge.ContractCycle(inLine, o.ticket.Key, p.Key) {
				place(po)
			}
		}
		out = append(out, o)
	}
	for _, o := range line {
		place(o)
	}
	return out
}

// inLine are run r's tickets ts with a place in repo's line: those a newer
// run has not taken up (seen marks each), neither merged nor closed.
func inLine(r store.Run, ts []store.Ticket, repo string, state map[string]string, seen map[string]bool) []store.Ticket {
	var out []store.Ticket
	for _, t := range ts {
		if seen[t.Key] {
			continue
		}
		seen[t.Key] = true
		if !slices.Contains(endStates, state[t.Key]) && strings.EqualFold(ticketRepo(r, t), repo) {
			out = append(out, t)
		}
	}
	return out
}

// runRows are every run, newest first, with each run's tickets.
func (b *backend) runRows(ctx context.Context) ([]store.Run, [][]store.Ticket, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store says what it was doing
	}
	slices.SortFunc(runs, func(x, y store.Run) int { return cmp.Compare(y.ID, x.ID) })
	rows := make([][]store.Ticket, len(runs))
	for i, r := range runs {
		if rows[i], err = b.st.ListTickets(ctx, r.ID); err != nil {
			return nil, nil, err //nolint:wrapcheck // as above
		}
	}
	return runs, rows, nil
}

// lineStates are what the line knows of every ticket of afm's, by key:
// state is its state in its newest run, or done when a run merged it, and
// pr is the pull request it is judged by, from its newest run that opened
// one.
type lineStates struct {
	state map[string]string
	pr    map[string]linePR
}

// linePR is a ticket's pull request in its repo.
type linePR struct {
	repo string
	pr   int
}

// lineStatesOf reads lineStates from rows, each run's tickets, runs newest
// first. A ticket counts as merged when its newest row that has a pull
// request, or is done, is done: a newer run that only resumed or queued
// it, with no pull request of its own, does not undo the merge. Otherwise
// a ticket resumed in a newer run after an older run merged it would hold
// its consumers for hours.
func lineStatesOf(runs []store.Run, rows [][]store.Ticket) lineStates {
	ls := lineStates{state: map[string]string{}, pr: map[string]linePR{}}
	decided := map[string]bool{}
	for i, r := range runs {
		for _, t := range rows[i] {
			ls.add(r, t, decided)
		}
	}
	return ls
}

// add takes run r's row t, rows newest first: the first sets its state,
// and the first with a pull request, or done, decides whether it merged.
func (ls lineStates) add(r store.Run, t store.Ticket, decided map[string]bool) {
	if _, seen := ls.state[t.Key]; !seen {
		ls.state[t.Key] = t.State
	}
	if decided[t.Key] || (t.PR == 0 && t.State != scheduler.StateDone) {
		return
	}
	decided[t.Key] = true
	if t.PR != 0 {
		ls.pr[t.Key] = linePR{repo: ticketRepo(r, t), pr: t.PR}
	}
	if t.State == scheduler.StateDone {
		ls.state[t.Key] = scheduler.StateDone
	}
}

// turnIn is key's turn in line. Only open pull requests moving toward
// merge hold a place in it; a ticket that is not moving steps out of it
// (stepOut) until it moves again, so one stuck ticket never stops the line.
// The first moving pull request is next unless it builds on or
// touches what one that stepped out before it holds (blockedBy); one behind
// moving pull requests none of which is next is next only if it may pass
// them (mayPass). After the next, every one waits. A pull request GitHub
// has merged or closed leaves the line before afm records it, so the one
// behind it is next at once.
func (b *backend) turnIn(ctx context.Context, line []openPR, ls lineStates, key string) turn {
	holds := b.decisionHolds(ctx)
	newest := ls.state
	c := &cycles{b: b, line: line, producers: lineProducers(line), green: map[string]string{}, out: map[string]string{}, holds: holds,
		prs: ls.pr, read: map[string]github.Pull{}}
	waits := b.withGraph(ctx, line, lineWaits(line))
	given := false
	var ahead []openPR
	var out []stepped
	for _, o := range line {
		st := b.stepOut(ctx, o, holds)
		why, red, gone := st.why, st.red, st.gone
		if !gone {
			c.out[o.ticket.Key] = why
		}
		switch {
		case gone && o.ticket.Key != key:
			c.gone = append(c.gone, o.ticket.Key)
			continue
		case why != "" && o.ticket.Key == key:
			return turn{inLine: true, out: why, red: red}
		case why != "":
			out = append(out, stepped{openPR: o, why: why, pr: st.pr, parked: st.parked})
			continue
		}
		c.moving = append(c.moving, o.ticket.Key)
		circular := c.circular(ctx, o)
		wait, cycle := c.producerWait(ctx, o, newest)
		on := cmp.Or(circular, b.blockedBy(ctx, o, out, waits, c), wait)
		next := !given && on == "" && (len(ahead) == 0 || b.mayPass(ctx, o, c.notInCycleWith(o, ahead), newest))
		given = given || next
		if next && cycle != "" {
			c.tell(o, cycle)
		}
		if o.ticket.Key == key {
			return turn{inLine: true, next: next, ahead: len(ahead), on: on, cycle: cycle, circular: circular != ""}
		}
		ahead = append(ahead, o)
	}
	return turn{}
}

// steppedOut are those of repo's line that stepped out of it, in build
// order, for Ready to merge to show; empty outside a line or when the
// line cannot be read, which is logged.
func (b *backend) steppedOut(ctx context.Context, repo string) []stepped {
	line, _, err := b.mergeLine(ctx, repo)
	if err != nil {
		b.cfg.Log.Warn("read the merge line", "repo", repo, "err", err)
		return nil
	}
	holds := b.decisionHolds(ctx)
	var out []stepped
	for _, o := range line {
		if st := b.stepOut(ctx, o, holds); st.why != "" && !st.gone {
			out = append(out, stepped{openPR: o, why: st.why, pr: st.pr, parked: st.parked})
		}
	}
	return out
}

// lineStep is where a ticket of the line stands: why it is not moving
// toward merge, "" while it is; red, a pull request out of the line
// because its CI failed; gone, a pull request GitHub merged or closed; and
// pr, its pull request as GitHub has it, as "#12 open on GitHub". parked
// is one out of the line until a person acts (held, stalled, or waiting on
// a decision): a file it shares holds nobody.
type lineStep struct {
	why, pr           string
	red, gone, parked bool
}

// stepOut is where o stands. A ticket not in review (held, stalled,
// queued, building, interrupted), or a pull request that waits on a
// person's decision or whose CI failed (red), is not moving. Whatever o's
// state, a pull request GitHub merged or closed is gone: a ticket whose
// run stopped before it saw the merge holds nobody. A pull
// request that cannot be read is logged and kept in its place.
func (b *backend) stepOut(ctx context.Context, o openPR, holds map[string]int64) lineStep {
	t := o.ticket
	if t.PR == 0 {
		return lineStep{why: stateWaits(t), pr: "no pull request yet", parked: parkedState(t)}
	}
	prs, err := b.cfg.PRs(o.repo())
	var p github.Pull
	if err == nil {
		p, err = prs.Pull(ctx, t.PR)
	}
	if err != nil {
		b.cfg.Log.Warn("read a pull request in the merge line", "ticket", t.Key, "pr", t.PR, "err", err)
		s := lineStep{pr: fmt.Sprintf("#%d, which GitHub could not be read for", t.PR)}
		if t.State != scheduler.StateReview {
			s.why, s.parked = stateWaits(t), parkedState(t)
		}
		return s
	}
	s := lineStep{pr: fmt.Sprintf("#%d %s on GitHub", t.PR, cmp.Or(strings.ToLower(string(p.State)), "unknown"))}
	switch {
	case p.State != github.Open:
		s.gone = true
	case t.State != scheduler.StateReview:
		s.why, s.parked = stateWaits(t), parkedState(t)
	default:
		s.why, s.red = b.reviewWaits(ctx, prs, p, t, holds)
		_, s.parked = holds[t.Key]
	}
	return s
}

// parkedState is whether t's state keeps it out of the line until a person
// acts: held or stalled. Interrupted, queued or building ones are still on
// their way.
func parkedState(t store.Ticket) bool {
	return t.State == scheduler.StateHeld || t.State == scheduler.StateStalled
}

// reviewWaits is why t's open pull request p, in review, is not moving
// toward merge, "" while it is: it waits on a person's decision, or its
// CI failed (red). Checks that cannot be read are logged and keep it
// moving.
func (b *backend) reviewWaits(ctx context.Context, prs pullRequests, p github.Pull, t store.Ticket, holds map[string]int64) (why string, red bool) {
	if id, held := holds[t.Key]; held {
		return fmt.Sprintf("waits on decision %d", id), false
	}
	c, err := prs.Checks(ctx, p.HeadSHA)
	if err != nil {
		b.cfg.Log.Warn("read the checks of a pull request in the merge line", "ticket", t.Key, "pr", t.PR, "err", err)
		return "", false
	}
	if c.Completed() && len(c.Failing) > 0 {
		return "CI failed: " + strings.Join(c.Failing, ", "), true
	}
	return "", false
}

// stateWaits is t's state and why it waits, said once: a wait that already
// starts with the state, as "resumed: starts when the run next reads the
// tracker" does, is not prefixed with it again.
func stateWaits(t store.Ticket) string {
	switch {
	case t.Waits == "":
		return t.State
	case strings.HasPrefix(t.Waits, t.State+":"):
		return t.Waits
	}
	return t.State + ": " + t.Waits
}

// countedElsewhere is why o stepped out, out, as the line read it, when the
// line counts o's ticket in another run, in: the line goes by a ticket's
// newest run, so a row there that is not moving holds back o's pull
// request, and the person is told which run holds it.
func countedElsewhere(o, in openPR, out string) string {
	return fmt.Sprintf("afm counts %s in run %d, where it is %s, not in run %d, whose pull request #%d this is",
		o.ticket.Key, in.run.ID, out, o.run.ID, o.ticket.PR)
}

// decisionHolds are the open decisions by each ticket they hold; ones that
// cannot be read are logged, and none counts.
func (b *backend) decisionHolds(ctx context.Context) map[string]int64 {
	ds, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		b.cfg.Log.Warn("read the open decisions for the merge line", "err", err)
		return nil
	}
	out := map[string]int64{}
	for _, d := range ds {
		for _, k := range d.Hold {
			if _, ok := out[k]; !ok {
				out[k] = d.ID
			}
		}
	}
	return out
}

// blockedBy is the first of out, those that stepped out ahead of o, that o
// may not go before, as "<ticket> (<pull request>), which stepped out of
// the merge line (<why>): <reason>", its pull request as GitHub has it;
// "" when none. One that waits on o, directly or
// through others, by waits of any kind, never holds it: neither could ever
// move. Nor does one that uses o's contracts as o uses
// its: of a contract cycle the one moving goes first, as producerWait says.
// Nor does a parked one o only shares a file with: o goes on
// without it, and it is told it may need to catch up.
func (b *backend) blockedBy(ctx context.Context, o openPR, out []stepped, waits map[string][]scheduler.Wait, c *cycles) string {
	for _, s := range out {
		if c.inCycle(o, s.ticket.Key) {
			continue
		}
		why, file := b.buildsOn(ctx, o, s.openPR)
		if why == "" {
			continue
		}
		if s.parked && file != "" {
			b.sayWentAhead(ctx, o, s, file)
			continue
		}
		if path := waitPath(waits, s.ticket.Key, o.ticket.Key); path != "" {
			b.sayWaitCycle(ctx, o, s, path)
			continue
		}
		return fmt.Sprintf("%s (%s), which stepped out of the merge line (%s): %s", s.ticket.Key, s.pr, s.why, why)
	}
	return ""
}

// buildsOn is why o may not merge before s, "" when it may: it is blocked
// by or builds on s, it uses a contract s writes, they share a surface of
// their plan, or their pull requests change the same file, which file
// names. Files that cannot be read count as shared, with no file named. s
// never holds o back when it joined the run while o's pull request was
// open.
func (b *backend) buildsOn(ctx context.Context, o, s openPR) (why, file string) {
	if o.run.ID == s.run.ID && s.plan != nil && s.plan.OpenWhenJoined(o.ticket.Key, s.ticket.Key) {
		return "", ""
	}
	beside := func(surface string) bool { return b.addsBeside(ctx, o, s, surface) }
	if why := planBuildsOn(o, s, beside); why != "" {
		return why, ""
	}
	if s.ticket.PR == 0 {
		return "", ""
	}
	mine, ok := b.prFiles(ctx, o)
	if !ok {
		return "afm could not read the files of " + o.ticket.Key + "'s pull request", ""
	}
	theirs, ok := b.prFiles(ctx, s)
	if !ok {
		return "afm could not read the files of " + s.ticket.Key + "'s pull request", ""
	}
	if i := slices.IndexFunc(mine, func(f string) bool { return slices.Contains(theirs, f) }); i >= 0 {
		return "they change the same file " + mine[i], mine[i]
	}
	return "", ""
}

// sayWentAhead records on s, parked out of the line, once per pull
// request, that o went ahead of it though they change file, so s's pull
// request may need to catch up with the base when it comes back.
func (b *backend) sayWentAhead(ctx context.Context, o openPR, s stepped, file string) {
	body := fmt.Sprintf("%s (#%d) went ahead of it in the merge line while it stepped out, though they change the same file %s: "+
		"its pull request #%d may need to catch up with the base when it comes back", o.ticket.Key, o.ticket.PR, file, s.ticket.PR)
	evs, err := b.st.ListKindEvents(ctx, s.run.ID, EventLineWentAhead)
	if err != nil {
		b.cfg.Log.Warn("read the merge line's went-ahead notes", "ticket", s.ticket.Key, "err", err)
		return
	}
	if slices.ContainsFunc(evs, func(e store.Event) bool { return e.Subject == s.ticket.Key && e.Body == body }) {
		return
	}
	if _, err := b.st.AppendEvent(ctx, store.Event{RunID: s.run.ID, Kind: EventLineWentAhead, Subject: s.ticket.Key, Body: body}); err != nil {
		b.cfg.Log.Warn("record a pull request that went ahead in the merge line", "ticket", s.ticket.Key, "err", err)
		return
	}
	b.cfg.Log.Info("the merge line does not wait on a parked ticket for a file they share",
		"repo", o.repo(), "ahead", o.ticket.Key, "over", s.ticket.Key, "file", file)
}

// planBuildsOn is why o's plan says it may not merge before s: s blocks
// it or it builds on s, it uses a contract s writes, or they share a
// conflict set's surface; "" when it says none. Neither the contract nor
// the conflict set of a surface beside says o only adds to is waited on.
func planBuildsOn(o, s openPR, beside func(surface string) bool) string {
	if o.plan == nil {
		return ""
	}
	e, ok := o.plan.Ticket(o.ticket.Key)
	if !ok {
		return ""
	}
	if slices.Contains(slices.Concat(e.DependsOn, e.BuildsOn, e.WaitsForTickets), s.ticket.Key) {
		return "it builds on " + s.ticket.Key
	}
	if c := contractOf(o, e, s, beside); c != "" {
		return fmt.Sprintf("it uses the %s contract %s writes", c, s.ticket.Key)
	}
	if o.run.ID != s.run.ID {
		return ""
	}
	if surface, shared := o.plan.Shared(o.ticket.Key, s.ticket.Key); shared && !beside(surface) {
		return "they share the surface " + surface
	}
	return ""
}

// contractOf is the surface o (planned as e) uses that s writes, by its
// plan, but those beside says o only adds to; "" when none, or when an
// operator released o's wait on s.
func contractOf(o openPR, e plan.Entry, s openPR, beside func(surface string) bool) string {
	if s.plan == nil || o.plan.ContractReleased(o.ticket.Key, s.ticket.Key) {
		return ""
	}
	// In one run the plan's one rule says it, as afm merge reads it, so a
	// ticket that joined after o is no writer o waits on.
	if o.run.ID == s.run.ID {
		if used := o.plan.ContractOf(o.ticket.Key, s.ticket.Key); used != "" && !beside(used) {
			return used
		}
		return ""
	}
	se, ok := s.plan.Ticket(s.ticket.Key)
	if !ok {
		return ""
	}
	for _, c := range e.Consumes {
		used := o.plan.SurfaceOf(e.Ticket, c)
		if slices.ContainsFunc(se.Produces, func(p string) bool { return s.plan.SurfaceOf(se.Ticket, p) == used }) && !beside(used) {
			return c
		}
	}
	return ""
}

// besideSkip drops, for afm merge, the producers of o's run whose surface
// o only adds to, as the merge line does. It is called while the
// merge runs, so ctx is still the merge's.
func (b *backend) besideSkip(ctx context.Context, o openPR) func(merge.Producer) bool {
	return func(p merge.Producer) bool {
		if p.Surface == "" {
			return false
		}
		w, err := b.st.GetTicket(ctx, o.run.ID, p.Key)
		return err == nil && b.addsBeside(ctx, o, openPR{run: o.run, ticket: w, plan: o.plan}, p.Surface)
	}
}

// addsBeside is whether o only adds to surface beside its writer w, so
// it does not wait on w's contract there: o writes surface too,
// and its pull request changes no file w's does. Without both pull
// requests, or with files that cannot be read, it waits.
func (b *backend) addsBeside(ctx context.Context, o, w openPR, surface string) bool {
	if o.plan == nil || !o.plan.WritesSurface(o.ticket.Key, surface) || o.ticket.PR == 0 || w.ticket.PR == 0 {
		return false
	}
	return !b.sharesFiles(ctx, o, []openPR{w})
}

// mayPass is whether o may go before those ahead of it: every ticket it is
// blocked by has merged (or is none of afm's), and it changes no file any
// of them changes, so merging it first neither breaks it nor them. A read
// that fails is logged and keeps it in its place.
func (b *backend) mayPass(ctx context.Context, o openPR, ahead []openPR, newest map[string]string) bool {
	return blockersMerged(o, newest) && !b.sharesFiles(ctx, o, ahead)
}

// blockersMerged is whether every ticket o is blocked by in its plan has
// merged, was dropped from its run, or is none of afm's.
func blockersMerged(o openPR, newest map[string]string) bool {
	return !slices.ContainsFunc(planBlockers(o), func(k string) bool {
		st, ours := newest[k]
		return ours && st != scheduler.StateDone && st != scheduler.StateDropped
	})
}

// sharesFiles is whether o's pull request changes a file any of ahead's
// does; a read that fails is logged and counts as sharing.
func (b *backend) sharesFiles(ctx context.Context, o openPR, ahead []openPR) bool {
	files, ok := b.prFiles(ctx, o)
	if !ok {
		return true
	}
	for _, a := range ahead {
		theirs, ok := b.prFiles(ctx, a)
		if !ok || slices.ContainsFunc(files, func(f string) bool { return slices.Contains(theirs, f) }) {
			return true
		}
	}
	return false
}

// prFiles are the files o's pull request changes; ok is false, logged,
// when they cannot be read.
func (b *backend) prFiles(ctx context.Context, o openPR) ([]string, bool) {
	prs, err := b.cfg.PRs(o.repo())
	var files []string
	if err == nil {
		files, err = prs.ChangedFiles(ctx, o.ticket.PR)
	}
	if err != nil {
		b.cfg.Log.Warn("read the files of a pull request in the merge line", "ticket", o.ticket.Key, "pr", o.ticket.PR, "err", err)
		return nil, false
	}
	return files, true
}
