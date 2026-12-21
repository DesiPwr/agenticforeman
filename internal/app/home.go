package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Home is every epic the server knows, one card each, newest activity
// first: those it follows (intake by epic) and those known only from runs
// planned for them. Each card says what waits on a person and the plan
// usage its runs used; the week's usage now is the server's own reading.
func (b *backend) Home(ctx context.Context) (api.Home, error) {
	fs, err := b.st.ListFollows(ctx)
	if err != nil {
		return api.Home{}, err //nolint:wrapcheck // the store says what it was doing
	}
	deadline := time.Now().Add(b.statuses.wait)
	byEpic, err := b.runsByEpic(ctx, deadline)
	if err != nil {
		return api.Home{}, err
	}
	out := api.Home{Epics: []api.HomeEpic{}, Week: homeWeek(b.planUsage.Reading()), TrackerLimit: b.trackerLimit(time.Local)}
	for _, f := range fs {
		e, err := b.epicView(ctx, f, false, deadline)
		if err != nil {
			return api.Home{}, err
		}
		c, err := b.homeCard(ctx, e, f, byEpic[f.Epic])
		if err != nil {
			return api.Home{}, err
		}
		c.ActiveAt = latest(c.ActiveAt, f.ReadAt, f.CreatedAt)
		out.Epics = append(out.Epics, c)
		delete(byEpic, f.Epic)
	}
	for epic, runs := range byEpic {
		c, err := b.homeCard(ctx, api.Epic{EpicRow: api.EpicRow{Epic: epic}}, store.IntakeFollow{}, runs)
		if err != nil {
			return api.Home{}, err
		}
		out.Epics = append(out.Epics, c)
	}
	sortHome(out.Epics)
	if out.Unplaced, err = b.unplaced(ctx); err != nil {
		return api.Home{}, err
	}
	if out.Pins, err = b.homePins(ctx); err != nil {
		return api.Home{}, err
	}
	return out, nil
}

// unplaced are the tickets plans left in the tracker's ready state for
// want of a kept project holding their repo.
func (b *backend) unplaced(ctx context.Context) ([]api.UnplacedTicket, error) {
	us, err := b.st.ListUnplaced(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.UnplacedTicket, len(us))
	for i, u := range us {
		out[i] = api.UnplacedTicket{Ticket: u.Ticket, Repo: u.Repo, Epic: u.Epic, How: unplacedHow(u.Repo), Since: u.CreatedAt}
	}
	return out, nil
}

// trackerLimit says until when Linear is rate-limited, in loc, and is
// empty while it is not.
func (b *backend) trackerLimit(loc *time.Location) string {
	if b.cfg.Linear == nil {
		return ""
	}
	until := b.cfg.Linear.Until()
	if until.IsZero() {
		return ""
	}
	return "Linear is rate-limited until " + until.In(loc).Format("15:04")
}

// runsByEpic is every run with an epic, by the card it shows under (see
// placeRun), newest first. Runs whose card only the tracker can say ask it
// for their tickets' epics until deadline (see ticketEpics); a run it has
// not answered for yet shows under its own project, or not at all.
func (b *backend) runsByEpic(ctx context.Context, deadline time.Time) (map[string][]store.Run, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	places := make([]runPlace, 0, len(runs))
	var ask []string
	for _, r := range runs {
		pl, err := b.placeRun(ctx, r)
		if err != nil {
			return nil, err
		}
		if pl.home == "" {
			ask = append(ask, pl.keys...)
		}
		places = append(places, pl)
	}
	epics, err := b.ticketEpics(ctx, ask, deadline)
	if err != nil {
		return nil, err
	}
	out := map[string][]store.Run{}
	for _, pl := range places {
		epic := cmp.Or(pl.home, pl.trackerHome(epics))
		if epic != "" {
			out[epic] = append(out[epic], pl.run)
		}
	}
	return out, nil
}

// homeCard is e's card on Home, with what it needs of a person, where it
// stands, what afm does on it now and next, its runs newest first, their
// plan usage and its newest activity. A followed epic's card says so: f is
// the document afm follows for it, zero when none.
func (b *backend) homeCard(ctx context.Context, e api.Epic, f store.IntakeFollow, runs []store.Run) (api.HomeEpic, error) {
	c := api.HomeEpic{EpicRow: e.EpicRow, Followed: f.ID != 0, ReadAt: e.ReadAt, StoppedAt: e.StoppedAt, StopReason: e.StopReason, Runs: []int64{}}
	need, err := b.needsMe(ctx, e, runs)
	if err != nil {
		return api.HomeEpic{}, err
	}
	c.NeedsMe = need
	if err := b.cardStage(ctx, &c, e, runs); err != nil {
		return api.HomeEpic{}, err
	}
	if c.Activity, err = b.epicActivity(ctx, c.Stage, c.Outcome, e, c.NeedsMe, f, runs); err != nil {
		return api.HomeEpic{}, err
	}
	for _, r := range runs {
		c.Runs = append(c.Runs, r.ID)
		c.ActiveAt = latest(c.ActiveAt, r.StartedAt)
		used, known, err := b.runUsage(ctx, r.ID)
		if err != nil {
			return api.HomeEpic{}, err
		}
		c.Usage += used
		c.UsageKnown = c.UsageKnown || known
	}
	if e.StartedAt != nil {
		c.ActiveAt = latest(c.ActiveAt, *e.StartedAt)
	}
	return c, nil
}

// runUsage is the weekly plan usage a run used, from its first reading to
// its last, and whether it read any.
func (b *backend) runUsage(ctx context.Context, run int64) (float64, bool, error) {
	ss, err := b.samples(ctx, run)
	if err != nil {
		return 0, false, err
	}
	start, end := planSpan(ss)
	if start == nil {
		return 0, false, nil
	}
	return max(end.Weekly-start.Weekly, 0), true, nil
}

// latest is the newest of cur and ts, nil while every one is zero.
func latest(cur *time.Time, ts ...time.Time) *time.Time {
	for _, t := range ts {
		if !t.IsZero() && (cur == nil || t.After(*cur)) {
			at := t
			cur = &at
		}
	}
	return cur
}

// sortHome puts the newest activity first, an epic with none last, and a
// tie by key.
func sortHome(es []api.HomeEpic) {
	slices.SortStableFunc(es, func(x, y api.HomeEpic) int {
		switch {
		case x.ActiveAt == nil && y.ActiveAt != nil:
			return 1
		case x.ActiveAt != nil && y.ActiveAt == nil:
			return -1
		case x.ActiveAt != nil && !x.ActiveAt.Equal(*y.ActiveAt):
			return y.ActiveAt.Compare(*x.ActiveAt)
		}
		return strings.Compare(x.Epic, y.Epic)
	})
}

func homeWeek(r planReading) api.HomeWeek {
	w := api.HomeWeek{Weekly: r.Weekly, Reading: r.Reading, Failed: r.Failed}
	if !r.At.IsZero() {
		w.At = &r.At
	}
	return w
}

// needsMe is what epic e waits on a person for, each thing once: its
// questions, its drafts and changes to approve (one item, as Approve all
// decides them), its runs' plans to approve, its pull requests ready to
// merge, and each ticket held or sent back by QA in its newest run. A
// GitHub read that fails is said in Problem; the rest still shows.
func (b *backend) needsMe(ctx context.Context, e api.Epic, runs []store.Run) (api.NeedsMe, error) {
	var n api.NeedsMe
	qs, err := b.epicQuestions(ctx, e, runs)
	if err != nil {
		return n, err
	}
	n.Items = qs
	if e.Waiting > 0 {
		n.Items = append(n.Items, api.NeedItem{Kind: api.NeedApprove, Count: e.Waiting,
			Text: fmt.Sprintf("%d %s for approval", e.Waiting, plural(e.Waiting, "draft or change waits", "drafts and changes wait"))})
	}
	plans, err := b.plansToApprove(ctx, runs)
	if err != nil {
		return n, err
	}
	n.Items = append(n.Items, plans...)
	if len(runs) > 0 {
		prs, err := b.prNeeds(ctx, runs)
		if err != nil {
			return n, err
		}
		n.Items, n.Problem, n.Approvals = append(n.Items, prs.items...), prs.problem, prs.approvals
	}
	work, err := b.ticketNeeds(ctx, runs)
	if err != nil {
		return n, err
	}
	n.Items = append(n.Items, work...)
	for _, it := range n.Items {
		n.Count += it.Count
	}
	return n, nil
}

// prNeeds are the runs' open pull requests that need a person, ready to
// merge then blocked on review, in build order, as afm last recorded them:
// GitHub is read in the background (readPRs), and the page waits on it
// only briefly. Problem says which GitHub could not be read; the rest
// still show.
func (b *backend) prNeeds(ctx context.Context, runs []store.Run) (prNeedList, error) {
	open, err := b.runsPRs(ctx, runs)
	if err != nil {
		return prNeedList{}, err
	}
	b.readPRs(ctx, open)
	recs := map[int64]map[string]store.PRWait{}
	var out prNeedList
	var ready, review []api.NeedItem
	var failed []string
	for _, o := range open {
		if why := b.prReads.failure(o); why != "" {
			failed = append(failed, fmt.Sprintf("#%d (%s): %s", o.ticket.PR, o.ticket.Key, why))
			continue
		}
		w, ok, err := b.recordedWait(ctx, o, recs)
		if err != nil {
			return prNeedList{}, err
		}
		if !ok {
			continue
		}
		ready, review = needOf(w, ready, review)
		if w.forApproval() {
			a, err := b.approvalWait(ctx, w)
			if err != nil {
				return prNeedList{}, err
			}
			out.approvals = append(out.approvals, a)
		}
	}
	if len(failed) > 0 {
		out.problem = "the pull requests waiting on you could not all be read: " + strings.Join(failed, "; ")
	}
	out.items = slices.Concat(ready, review)
	return out, nil
}

// needOf adds w's needs-me item to ready or review; a wait on CI, a held
// ticket's, or one for another ticket to merge first is on no
// person here.
func needOf(w prWait, ready, review []api.NeedItem) ([]api.NeedItem, []api.NeedItem) {
	switch w.rec.Kind {
	case store.PRWaitCI, store.PRWaitHeld, store.PRWaitOrder:
	case store.PRWaitReady:
		ready = append(ready, w.need())
	default:
		review = append(review, w.need())
	}
	return ready, review
}

// recordedWait is o's wait as recorded, reading its run's waits into recs
// once; ok is false when none is recorded for its pull request.
func (b *backend) recordedWait(ctx context.Context, o openPR, recs map[int64]map[string]store.PRWait) (prWait, bool, error) {
	if recs[o.run.ID] == nil {
		got, err := b.st.PRWaits(ctx, o.run.ID)
		if err != nil {
			return prWait{}, false, err //nolint:wrapcheck // the store says what it was doing
		}
		recs[o.run.ID] = got
	}
	w, ok := storedWait(o, recs[o.run.ID][o.ticket.Key])
	return w, ok, nil
}

// prNeedList is prNeeds' answer: the needs-me items, the approvals among
// them, and what could not be read.
type prNeedList struct {
	items     []api.NeedItem
	approvals []api.ApprovalWait
	problem   string
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// epicQuestions are the epic's open questions: review's, then those asked
// in its runs, each once.
func (b *backend) epicQuestions(ctx context.Context, e api.Epic, runs []store.Run) ([]api.NeedItem, error) {
	var out []api.NeedItem
	seen := map[int64]bool{}
	for _, q := range e.Questions {
		seen[q.ID] = true
		out = append(out, api.NeedItem{Kind: api.NeedQuestion, Count: 1, Decision: q.ID, Run: q.RunID, Text: q.Question})
	}
	if len(runs) == 0 {
		return out, nil
	}
	open, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, d := range open {
		if seen[d.ID] || !slices.ContainsFunc(runs, func(r store.Run) bool { return r.ID == d.RunID }) {
			continue
		}
		seen[d.ID] = true
		out = append(out, api.NeedItem{Kind: api.NeedQuestion, Count: 1, Decision: d.ID, Run: d.RunID, Text: d.Question})
	}
	return out, nil
}

// plansToApprove are the plans of runs that wait for a person, oldest
// run first.
func (b *backend) plansToApprove(ctx context.Context, runs []store.Run) ([]api.NeedItem, error) {
	var out []api.NeedItem
	for _, r := range slices.Backward(runs) {
		if r.State != store.RunPlanned {
			continue
		}
		saved, err := b.st.GetPlan(ctx, r.ID)
		if err != nil {
			// A run planned by an older afm may have no plan to approve.
			continue
		}
		st, err := b.planState(ctx, r, saved)
		if err != nil {
			return nil, err
		}
		if st.state == api.PlanWaiting {
			out = append(out, api.NeedItem{Kind: api.NeedPlan, Count: 1, Run: r.ID, Text: fmt.Sprintf("run %d's plan waits for approval", r.ID)})
		}
	}
	return out, nil
}

// ticketNeeds are the runs' tickets held for a person, with why, then those
// QA sent back that no run took up yet. Each ticket counts in its newest
// run (runs come newest first).
func (b *backend) ticketNeeds(ctx context.Context, runs []store.Run) ([]api.NeedItem, error) {
	newest, err := b.newestIn(ctx, runs)
	if err != nil {
		return nil, err
	}
	var holds, qa []api.NeedItem
	for _, o := range newest {
		h, err := b.heldNeed(ctx, o)
		if err != nil {
			return nil, err
		}
		holds = append(holds, h...)
		bounced, where, err := b.bouncedRun(ctx, o.ticket.Key)
		if err != nil {
			return nil, err
		}
		if bounced != 0 {
			qa = append(qa, api.NeedItem{Kind: api.NeedQA, Count: 1, Run: bounced, Ticket: o.ticket.Key, PR: o.ticket.PR, Text: "QA sent it back" + where})
		}
	}
	return slices.Concat(holds, qa), nil
}

// newestIn is each ticket of runs (newest first) at its latest attempt,
// with that run's approved plan, in the order the runs list them. The
// latest attempt may be in a run not among runs, as when a ticket held in
// a run started with its key was merged by a later run of its epic: only
// that attempt counts.
func (b *backend) newestIn(ctx context.Context, runs []store.Run) ([]openPR, error) {
	var out []openPR
	seen := map[string]bool{}
	for _, r := range runs {
		ts, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store says what it was doing
		}
		p, err := b.approvedPlan(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			if seen[t.Key] {
				continue
			}
			seen[t.Key] = true
			o, err := b.latestAttempt(ctx, openPR{run: r, ticket: t, plan: p})
			if err != nil {
				return nil, err
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// latestAttempt is o's ticket in the newest run that has it, o itself when
// that is o's run.
func (b *backend) latestAttempt(ctx context.Context, o openPR) (openPR, error) {
	t, err := b.st.LatestTicket(ctx, o.ticket.Key)
	if err != nil {
		return openPR{}, err //nolint:wrapcheck // the store says what it was doing
	}
	if t.RunID == o.run.ID {
		return o, nil
	}
	r, err := b.st.GetRun(ctx, t.RunID)
	if err != nil {
		return openPR{}, err //nolint:wrapcheck // the store says what it was doing
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return openPR{}, err
	}
	return openPR{run: r, ticket: t, plan: p}, nil
}

// heldNeed is the ticket's item when its run holds it for a person, saying
// why as the report does; none otherwise. A stopped run holds nothing for a
// person: nothing acts on its holds until it is continued or built again,
// as Now/Next says.
func (b *backend) heldNeed(ctx context.Context, o openPR) ([]api.NeedItem, error) {
	t := o.ticket
	if t.State != scheduler.StateHeld || heldInStopped(o.run, t) {
		return nil, nil
	}
	cleared, err := b.st.HeldCleared(ctx, o.run.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	if _, gone := cleared[t.Key]; gone {
		return nil, nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, t.Key, heldKinds...)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	h := held(t, evs, o.plan)
	if t.PR == 0 {
		return []api.NeedItem{{Kind: api.NeedHeld, Count: 1, Run: o.run.ID, Ticket: t.Key, Text: h.Reason}}, nil
	}
	w, err := b.heldWait(ctx, o, h.Reason)
	if err != nil {
		return nil, err
	}
	return []api.NeedItem{w.need()}, nil
}

// bouncedRun is the run a ticket was done in when QA last sent it back,
// while no run has taken it up again and the tracker was not last read
// with it back in Ready for QA or later (see noticeQAPassed); zero when
// none waits. A bounce a run took shows until that run builds it again.
// where says which run builds it again (see bouncedWhere).
func (b *backend) bouncedRun(ctx context.Context, key string) (int64, string, error) {
	r, ok, err := b.rebuildingBounce(ctx, key)
	if err != nil || !ok {
		return 0, "", err
	}
	if r.TakenBy != 0 {
		return r.RunID, bouncedWhere(r.TakenBy, ""), nil
	}
	past, err := b.bouncePast(ctx, r)
	if err != nil || past {
		return 0, "", err
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.RunID, key, EventQABounced)
	if err != nil || len(evs) == 0 {
		return r.RunID, "", err //nolint:wrapcheck // store errors say what failed
	}
	last := readBody(evs[len(evs)-1].Body)
	return r.RunID, bouncedWhere(last.ToRun, last.Waits), nil
}

// rebuildingBounce is the ticket's newest QA bounce while it is not built
// again: no run took it, or the run that took it has not finished the
// ticket.
func (b *backend) rebuildingBounce(ctx context.Context, key string) (store.Resume, bool, error) {
	rs, err := b.st.ListResumes(ctx, key)
	if err != nil {
		return store.Resume{}, false, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, r := range slices.Backward(rs) {
		if r.Round == 0 {
			continue
		}
		if r.TakenBy == 0 {
			return r, true, nil
		}
		t, err := b.st.GetTicket(ctx, r.TakenBy, key)
		if errors.Is(err, store.ErrNotFound) {
			return r, true, nil
		}
		if err != nil {
			return store.Resume{}, false, err //nolint:wrapcheck // as above
		}
		ended := t.State == scheduler.StateDone || t.State == scheduler.StateClosed || t.State == scheduler.StateDropped
		return r, !ended, nil
	}
	return store.Resume{}, false, nil
}
