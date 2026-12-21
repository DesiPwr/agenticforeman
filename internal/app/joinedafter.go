package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventLineReordered is the event of a ticket that joined a run moved
// behind a pull request open when it joined, said once per pair: "joined
// after <ticket>'s pull request opened".
const EventLineReordered = "line_reordered"

// joinedPlan is run runID's plan p with every ticket that joined the run
// placed after the run's tickets whose pull request had opened by then, as
// afm records at join time. Read from the store on every read, it puts
// right plans saved before that record, or by a joiner that missed one, so an
// open pull request never waits on a later joiner. moved is every such
// placement p did not record.
func joinedPlan(ctx context.Context, st *store.Store, runID int64, p plan.Plan) (plan.Plan, []plan.Moved, error) {
	open, err := openWhenJoined(ctx, st, runID)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	out, moved := p.WithJoinedAfter(open)
	return out, moved, nil
}

// openWhenJoined is, by each ticket recorded as joining run runID, the
// run's tickets whose pull request opened before it first joined. One
// whose opening time an older afm did not save is left out.
func openWhenJoined(ctx context.Context, st *store.Store, runID int64) (map[string][]string, error) {
	evs, err := st.ListKindEvents(ctx, runID, scheduler.EventTicketJoined)
	if err != nil || len(evs) == 0 {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	ts, err := st.ListTickets(ctx, runID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	joined := map[string]time.Time{}
	for _, e := range evs {
		if _, ok := joined[e.Subject]; !ok {
			joined[e.Subject] = e.CreatedAt
		}
	}
	out := map[string][]string{}
	for key, at := range joined {
		for _, t := range ts {
			if t.Key != key && t.PR != 0 && !t.PROpenedAt.IsZero() && !t.PROpenedAt.After(at) {
				out[key] = append(out[key], t.Key)
			}
		}
	}
	return out, nil
}

// joinedTimes says when each ticket of run runID first joined it, from its
// ticket_joined events, read once on the first question. A ticket with
// none was planned with the run. A read that fails takes every ticket as
// planned, so each keeps waiting for its producers.
func joinedTimes(st *store.Store, runID int64) merge.Joined {
	var first map[string]time.Time
	return func(ctx context.Context, key string) (time.Time, bool) {
		if first == nil {
			first = map[string]time.Time{}
			evs, err := st.ListKindEvents(ctx, runID, scheduler.EventTicketJoined)
			if err != nil {
				return time.Time{}, false
			}
			for _, e := range evs {
				if was, ok := first[e.Subject]; !ok || e.CreatedAt.Before(was) {
					first[e.Subject] = e.CreatedAt
				}
			}
		}
		at, ok := first[key]
		return at, ok
	}
}

// sayReordered records, once per pair, each ticket of run r that joined
// after a pull request opened and that r's saved plan still puts ahead of
// it. The plan is read right on every read, so this is only what the
// merge line says about it.
func (b *backend) sayReordered(ctx context.Context, r store.Run) error {
	p, planned, err := b.savedPlan(ctx, r.ID)
	if err != nil || !planned {
		return err
	}
	_, moved, err := joinedPlan(ctx, b.st, r.ID, p)
	if err != nil || len(moved) == 0 {
		return err
	}
	evs, err := b.st.ListKindEvents(ctx, r.ID, EventLineReordered)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	for _, m := range moved {
		body := fmt.Sprintf("joined after %s's pull request opened", m.Open)
		if slices.ContainsFunc(evs, func(e store.Event) bool { return e.Subject == m.Joiner && e.Body == body }) {
			continue
		}
		if _, err := b.st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: EventLineReordered, Subject: m.Joiner, Body: body}); err != nil {
			return err //nolint:wrapcheck // as above
		}
		b.cfg.Log.Info("the merge line moved a joined ticket behind a pull request open when it joined",
			"run", r.ID, "ticket", m.Joiner, "after", m.Open)
	}
	return nil
}
