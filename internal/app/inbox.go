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
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldKinds are the events that say why a ticket is held or stalled and
// where its work is kept, as the report reads them.
var heldKinds = slices.Concat(scheduler.StallEventKinds, scheduler.CapacityEventKinds, scheduler.CIEventKinds)

// Inbox returns what needs the operator, in the order it is shown: the
// notices that GitHub's allowance is low and that a base afm merged into is
// red (whichever run is read), then open
// decisions in any run, plans waiting for approval in any run, then the
// run's pull requests waiting
// for a person, its held and stalled tickets, and the unread questions and
// other messages to the operator, then the tickets no kept project can
// take and the runs plan usage holds back. Each item says the
// run and ticket its page is found by.
func (b *backend) Inbox(ctx context.Context, ref api.RunRef) ([]api.InboxItem, error) {
	items, err := b.inboxItems(ctx, ref)
	if err != nil {
		return nil, err
	}
	limits, err := b.limitItems(ctx)
	if err != nil {
		return nil, err
	}
	presence, err := b.presenceItems(ctx)
	if err != nil {
		return nil, err
	}
	machines, err := b.machineItems(ctx)
	if err != nil {
		return nil, err
	}
	return slices.Concat(b.githubLimitItems(), b.baseItems(ctx), b.imageItems(ctx), presence, items, limits, machines), nil
}

// githubLimitItems is the notice that GitHub's allowance is low, first in
// the inbox, while it is; none otherwise.
func (b *backend) githubLimitItems() []api.InboxItem {
	notice := b.cfg.GitHub.Meter().LowNotice(time.Local)
	if notice == "" {
		return nil
	}
	return []api.InboxItem{{Kind: api.InboxGitHubLimit, Subject: "GitHub", Text: notice}}
}

func (b *backend) inboxItems(ctx context.Context, ref api.RunRef) ([]api.InboxItem, error) {
	open, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	unapplied, err := b.notAppliedItems(ctx)
	if err != nil {
		return nil, err
	}
	edits, err := b.criteriaEditItems(ctx)
	if err != nil {
		return nil, err
	}
	asks := slices.Concat(unapplied, decisionItems(open, b.canAsk()), edits)
	plans, err := b.waitingPlans(ctx)
	if err != nil {
		return nil, err
	}
	docs, err := b.followItems(ctx)
	if err != nil {
		return nil, err
	}
	runs, err := b.inboxRuns(ctx, ref)
	// Intake comes before any run, so with none yet the latest inbox is
	// what needs a person outside runs: decisions, plans, documents and
	// approvals.
	if ref == api.Latest && errors.Is(err, api.ErrNotFound) {
		approvals, err := b.otherApprovals(ctx, nil)
		return slices.Concat(asks, plans, docs, approvals), err
	}
	if err != nil {
		return nil, err
	}
	approvals, err := b.otherApprovals(ctx, runs)
	if err != nil {
		return nil, err
	}
	var filing, space, work, msgs []api.InboxItem
	for _, r := range runs {
		got, err := b.runItems(ctx, r)
		if err != nil {
			return nil, err
		}
		filing, space = append(filing, got.filing...), append(space, got.space...)
		work, msgs = append(work, got.work...), append(msgs, got.msgs...)
	}
	return slices.Concat(asks, filing, plans, docs, space, approvals, work, msgs), nil
}

// inboxRuns are the runs whose tickets and messages the inbox lists: the
// run ref names, or for the latest every running run, oldest first, so
// none hides behind a newer one, as Home lists them all. With
// no run running the latest is the newest run.
func (b *backend) inboxRuns(ctx context.Context, ref api.RunRef) ([]store.Run, error) {
	if ref == api.Latest {
		running, err := b.st.ListRuns(ctx, store.RunRunning)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		if len(running) > 0 {
			slices.SortFunc(running, func(x, y store.Run) int { return cmp.Compare(x.ID, y.ID) })
			return running, nil
		}
	}
	r, err := b.run(ctx, ref)
	if err != nil {
		return nil, err
	}
	return []store.Run{r}, nil
}

// runInbox is one run's part of the inbox, by where each part is shown.
type runInbox struct {
	filing, space, work, msgs []api.InboxItem
}

// runItems are run r's filings, disk notices, tickets and messages that
// need a person.
func (b *backend) runItems(ctx context.Context, r store.Run) (runInbox, error) {
	var out runInbox
	tickets, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return out, err //nolint:wrapcheck // store errors say what failed
	}
	if out.work, err = b.ticketItems(ctx, r, tickets); err != nil {
		return out, err
	}
	if out.msgs, err = b.messageItems(ctx, r); err != nil {
		return out, err
	}
	if out.space, err = b.diskItems(ctx, r); err != nil {
		return out, err
	}
	out.filing, err = b.filingItems(ctx, r)
	return out, err
}

// otherApprovals are the pull requests of every run but those of listed,
// whose items the inbox has already, that wait only on a person's
// approval, as afm last recorded them, so one never hides behind a newer
// run. A ticket counts in its newest run.
func (b *backend) otherApprovals(ctx context.Context, listed []store.Run) ([]api.InboxItem, error) {
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	slices.SortFunc(runs, func(x, y store.Run) int { return cmp.Compare(y.ID, x.ID) })
	seen := map[string]bool{}
	var items []api.InboxItem
	for _, r := range runs {
		tickets, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		shown := slices.ContainsFunc(listed, func(x store.Run) bool { return x.ID == r.ID })
		var open []store.Ticket
		for _, t := range tickets {
			newest := !seen[t.Key]
			seen[t.Key] = true
			if newest && !shown && t.State == scheduler.StateReview && t.PR != 0 {
				open = append(open, t)
			}
		}
		got, err := b.runApprovals(ctx, r, open)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}
	return items, nil
}

// runApprovals are the items of run r's open pull requests that wait only
// on a person's approval, as afm last recorded them.
func (b *backend) runApprovals(ctx context.Context, r store.Run, open []store.Ticket) ([]api.InboxItem, error) {
	if len(open) == 0 {
		return nil, nil
	}
	recs, err := b.st.PRWaits(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var items []api.InboxItem
	for _, t := range open {
		if w, ok := storedWait(openPR{run: r, ticket: t}, recs[t.Key]); ok && w.forApproval() {
			items = append(items, w.item())
		}
	}
	return items, nil
}

// ticketItems are the run's pull requests ready to merge or blocked on
// review, then its held tickets, then its stalled ones. A held ticket an
// open decision of the repo holds says it waits for that decision.
func (b *backend) ticketItems(ctx context.Context, r store.Run, tickets []store.Ticket) ([]api.InboxItem, error) {
	open, err := b.st.RepoOpenPersonDecisions(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	approved, err := b.approvedPlan(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	cleared, err := b.st.HeldCleared(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var holds, stalls []api.InboxItem
	for _, t := range tickets {
		if !shownWaiting(t, cleared) || heldInStopped(r, t) {
			continue
		}
		it, err := b.waitingItem(ctx, openPR{run: r, ticket: t, plan: approved}, open)
		if err != nil {
			return nil, err
		}
		if t.State == scheduler.StateHeld {
			holds = append(holds, it)
		} else {
			stalls = append(stalls, it)
		}
	}
	reviews, err := b.reviewItems(ctx, r, tickets, approved)
	if err != nil {
		return nil, err
	}
	return slices.Concat(reviews, ciFixWaits(r, tickets), leaseWaits(r, tickets), pinnedWaits(r, tickets), holds, stalls), nil
}

// leaseWaits are the run's tickets whose builder waits for a lease another
// ticket holds, saying which and who holds it.
func leaseWaits(r store.Run, tickets []store.Ticket) []api.InboxItem {
	var out []api.InboxItem
	for _, t := range tickets {
		if t.State == scheduler.StateBuilding && scheduler.WaitsForLease(t.Waits) {
			out = append(out, api.InboxItem{Kind: api.InboxLease, Subject: t.Key, RunID: r.ID, Ticket: t.Key, PR: t.PR, Reason: t.Waits, Text: t.Waits})
		}
	}
	return out
}

// reviewItems are the items of the run's open pull requests in review that
// need a person, as afm last recorded them: GitHub is read in the
// background (readPRs), and the inbox waits on it only briefly.
func (b *backend) reviewItems(ctx context.Context, r store.Run, tickets []store.Ticket, approved *plan.Plan) ([]api.InboxItem, error) {
	var open []openPR
	for _, t := range tickets {
		if t.State == scheduler.StateReview && t.PR != 0 {
			open = append(open, openPR{run: r, ticket: t, plan: approved})
		}
	}
	if len(open) == 0 {
		return nil, nil
	}
	b.readPRs(ctx, open)
	recs, err := b.st.PRWaits(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var out []api.InboxItem
	for _, o := range open {
		if it, ok := b.reviewItem(o, recs[o.ticket.Key]); ok {
			out = append(out, it)
		}
	}
	return out, nil
}

// ciFixWaits are the run's tickets in review whose CI fix round waits for
// another ticket, saying who holds what.
func ciFixWaits(r store.Run, tickets []store.Ticket) []api.InboxItem {
	var out []api.InboxItem
	for _, t := range tickets {
		if t.State == scheduler.StateReview && strings.HasPrefix(t.Waits, scheduler.CIFixWaits) {
			out = append(out, api.InboxItem{Kind: "ci", Subject: t.Key, RunID: r.ID, Ticket: t.Key, PR: t.PR, Reason: t.Waits, Text: t.Waits})
		}
	}
	return out
}

// waitingItem is a held or stalled ticket's item. A held one with a pull
// request also says its link and since when it waits.
func (b *backend) waitingItem(ctx context.Context, o openPR, open []store.PersonDecision) (api.InboxItem, error) {
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, heldKinds...)
	if err != nil {
		return api.InboxItem{}, err //nolint:wrapcheck // store errors say what failed
	}
	if o.ticket.State != scheduler.StateHeld {
		return heldItem("stalled", o.run.ID, stalled(o.ticket, evs)), nil
	}
	it := heldFor(o.run.ID, held(o.ticket, evs, o.plan), open)
	if o.ticket.PR == 0 {
		return it, nil
	}
	w, err := b.heldWait(ctx, o, it.Reason)
	if err != nil {
		return api.InboxItem{}, err
	}
	return w.withWait(it), nil
}

// reviewItem is the inbox item of an open pull request in review when it
// needs a person, from its recorded wait rec: ready to merge, or blocked
// on review. One GitHub could not be read for still shows, saying so, as
// the person may need to look; one pull request's failure never hides the
// rest of the inbox.
func (b *backend) reviewItem(o openPR, rec store.PRWait) (api.InboxItem, bool) {
	failed := b.prReads.failure(o)
	if failed == "" {
		w, ok := storedWait(o, rec)
		return w.item(), ok && rec.Kind != store.PRWaitHeld
	}
	t := o.ticket
	why := "it could not be read: " + failed
	return api.InboxItem{Kind: "merge", Subject: t.Key, RunID: o.run.ID, Ticket: t.Key, PR: t.PR, URL: prURL(o.repo(), t.PR), Reason: why,
		Text: fmt.Sprintf("pull request #%d is open; %s", t.PR, why)}, true
}

// heldInStopped reports whether t is held in r and r is stopped: nothing
// acts on the hold until the run is continued or its tickets built again,
// so it waits on no person. A ticket waiting for another's merge is the
// exception: afm serve resumes it on that merge whatever its run's state,
// so it shows what it waits for.
func heldInStopped(r store.Run, t store.Ticket) bool {
	return r.State == store.RunStopped && t.State == scheduler.StateHeld && !scheduler.WaitsForDecisionMerge(t)
}

// shownWaiting reports whether t is held or stalled with its item still in
// the inbox: one superseded or dismissed has left it.
func shownWaiting(t store.Ticket, cleared map[string]store.HeldClear) bool {
	_, gone := cleared[t.Key]
	return !gone && slices.Contains(waitingStates, t.State)
}

// messageItems are the run's unread messages to the operator, a builder's
// naming the ticket it builds.
func (b *backend) messageItems(ctx context.Context, r store.Run) ([]api.InboxItem, error) {
	msgs, err := b.st.Inbox(ctx, r.ID, operator)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var items []api.InboxItem
	for _, m := range msgs {
		it := api.InboxItem{Kind: "message", Subject: m.From, Text: m.Body, RunID: r.ID, Message: m.ID}
		if m.Kind == store.KindQuestion {
			it.Kind = "question"
		}
		if key, ok := strings.CutPrefix(m.From, hub.RoleBuilder+"-"); ok {
			it.Ticket = key
		}
		items = append(items, it)
	}
	return items, nil
}

// heldFor is a held ticket's item, saying the open decision it waits for
// when one holds it.
func heldFor(runID int64, h api.HeldTicket, open []store.PersonDecision) api.InboxItem {
	d, waits := decision.Holding(open, h.Ticket)
	if !waits {
		return heldItem("held", runID, h)
	}
	h.Reason = decision.Waits(d)
	it := heldItem("held", runID, h)
	it.Decision = d.ID
	return it
}

// heldItem is a held or stalled ticket as the report says it, so the inbox
// and the morning report never disagree on why.
func heldItem(kind string, runID int64, h api.HeldTicket) api.InboxItem {
	text := kind + ": " + h.Reason
	if h.Ref != "" {
		text += "; its work is in " + h.Ref
	}
	return api.InboxItem{ID: heldID(runID, h.Ticket), Kind: kind, Subject: h.Ticket, RunID: runID, Ticket: h.Ticket, PR: h.PR,
		Reason: h.Reason, Ref: h.Ref, Kept: h.Kept, Text: text}
}

// waitingPlans are the plans of every run that wait for a person to
// approve them, oldest run first.
func (b *backend) waitingPlans(ctx context.Context) ([]api.InboxItem, error) {
	runs, err := b.st.ListRuns(ctx, store.RunPlanned)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var items []api.InboxItem
	for _, r := range runs {
		saved, err := b.st.GetPlan(ctx, r.ID)
		if err != nil {
			// A run planned by an older afm may have no plan to approve.
			continue
		}
		st, err := b.planState(ctx, r, saved)
		if err != nil {
			return nil, err
		}
		if st.state != api.PlanWaiting {
			continue
		}
		p, err := plan.Load(saved.Body)
		if err != nil {
			return nil, fmt.Errorf("read run %d's plan: %w", r.ID, err)
		}
		items = append(items, api.InboxItem{Kind: "plan", Subject: r.Epic, RunID: r.ID,
			Text: fmt.Sprintf("the plan for run %d (%s, %d tickets) waits for approval", r.ID, r.Epic, len(p.Tickets))})
	}
	return items, nil
}
