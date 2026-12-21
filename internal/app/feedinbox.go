package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// limitItems are the inbox items the operator feed added: the
// tickets no kept project's repo can take, and the running runs that start
// no new ticket while plan usage is over their limit. A ticket whose repo a
// kept project holds now is afm's to route on the next plan, not a
// person's (see routedNotes).
func (b *backend) limitItems(ctx context.Context) ([]api.InboxItem, error) {
	us, _, err := b.splitUnplaced(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.InboxItem, 0, len(us))
	for _, u := range us {
		since := u.CreatedAt
		how := unplacedHow(u.Repo)
		out = append(out, api.InboxItem{Kind: api.InboxUnplaced, Subject: u.Ticket, Ticket: u.Ticket, Reason: how, Since: &since,
			Text: fmt.Sprintf("%s needs %s, which no kept project holds: %s", u.Ticket, u.Repo, how)})
	}
	usage, err := b.usageItems(ctx)
	if err != nil {
		return nil, err
	}
	return append(out, usage...), nil
}

// splitUnplaced is the tickets plans left unplaced whose repo no kept
// project holds still, and those whose repo one holds now.
func (b *backend) splitUnplaced(ctx context.Context) (left, routed []store.Unplaced, err error) {
	us, err := b.st.ListUnplaced(ctx)
	if err != nil || len(us) == 0 {
		return nil, nil, err //nolint:wrapcheck // the store says what it was doing
	}
	projects, err := b.Projects(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, u := range us {
		if _, _, ok := keptRepo(projects, u.Repo); ok {
			routed = append(routed, u)
			continue
		}
		left = append(left, u)
	}
	return left, routed, nil
}

// usageItems are the running runs waiting on plan usage: those whose
// usage, as the server last read it, is at or over the limit at which they
// start no new ticket, and those with tickets a turn was refused for plan
// usage, which wait on it whatever the server's reading.
func (b *backend) usageItems(ctx context.Context) ([]api.InboxItem, error) {
	runs, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	reading := b.planUsage.Reading()
	var out []api.InboxItem
	for _, r := range runs {
		waiting, since, err := b.usageWaiting(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		over := !reading.At.IsZero() && r.UsageMax > 0 && reading.Weekly >= r.UsageMax
		if !over && len(waiting) == 0 {
			continue
		}
		it := api.InboxItem{Kind: api.InboxUsageLimit, Subject: r.Epic, RunID: r.ID}
		var says []string
		if over {
			at := reading.At
			it.Since = &at
			// The server reads the conductor's usage alone: a ticket placed
			// on a worker under the limit still starts.
			it.Reason = fmt.Sprintf("the conductor's plan usage is %.0f%%, at or over run %d's %.0f%% limit", reading.Weekly*100, r.ID, r.UsageMax*100)
			says = append(says, "starts no new ticket on the conductor: "+it.Reason+"; a worker under the limit still takes them, "+
				"and the conductor takes them again once its usage falls below the limit, or raise the limit for its next run")
		}
		if len(waiting) > 0 {
			if it.Since == nil {
				it.Since = &since
			}
			tickets := strings.Join(waiting, ", ")
			it.Reason = strings.TrimPrefix(it.Reason+"; ", "; ") + scheduler.WaitPlanUsage + ": " + tickets
			says = append(says, fmt.Sprintf("%s: %s; each goes on by itself once usage falls below the run's limit, "+
				"with nothing for you to do", scheduler.WaitPlanUsage, tickets))
		}
		it.Text = fmt.Sprintf("run %d (%s) %s", r.ID, r.Epic, strings.Join(says, "; and it "))
		out = append(out, it)
	}
	return out, nil
}

// usageWaiting is each of a run's tickets waiting on plan usage after a
// turn was refused for it, as "KEY (figure)", and since when the earliest
// has waited.
func (b *backend) usageWaiting(ctx context.Context, runID int64) ([]string, time.Time, error) {
	tickets, err := b.st.ListTickets(ctx, runID)
	if err != nil {
		return nil, time.Time{}, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []string
	var since time.Time
	for _, t := range tickets {
		figure, ok := scheduler.UsageWaitFigure(t.Waits)
		if t.State != scheduler.StateQueued || !ok {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%s)", t.Key, figure))
		if since.IsZero() || t.UpdatedAt.Before(since) {
			since = t.UpdatedAt
		}
	}
	return out, since, nil
}
