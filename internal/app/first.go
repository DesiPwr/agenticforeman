package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.TicketFirster = (*backend)(nil)

// MarkFirst records tickets of a run marked first, or their marks cleared
// . A running run reads the marks at its next poll; a stopped one
// once continued. Only a run that can still build takes marks, and only on
// its own tickets, so a typo is refused rather than recorded and ignored.
func (b *backend) MarkFirst(ctx context.Context, ref api.RunRef, o api.FirstOptions) (api.FirstResult, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.FirstResult{}, err
	}
	if err := b.takesMarks(ctx, r); err != nil {
		return api.FirstResult{}, err
	}
	for _, key := range o.Tickets {
		in, err := b.inRun(ctx, r, key)
		if err != nil {
			return api.FirstResult{}, err
		}
		if !in {
			return api.FirstResult{}, fmt.Errorf("%s is not in run %d; add it with afm run --continue %d --first %s: %w", key, r.ID, r.ID, key, api.ErrNotFound)
		}
	}
	kind := scheduler.EventTicketFirst
	if o.Clear {
		kind = scheduler.EventTicketFirstCleared
	}
	if err := b.recordFirst(ctx, r.ID, kind, o.Tickets, o.By); err != nil {
		return api.FirstResult{}, err
	}
	marks, err := b.firstMarks(ctx, r.ID)
	if err != nil {
		return api.FirstResult{}, err
	}
	return api.FirstResult{RunID: r.ID, First: slices.Sorted(maps.Keys(marks))}, nil
}

// takesMarks refuses a run that will build nothing more: one planned and
// not started, whose plan decides its order, or one ended for good.
func (b *backend) takesMarks(ctx context.Context, r store.Run) error {
	switch r.State {
	case store.RunRunning:
		return nil
	case store.RunPlanned:
		return fmt.Errorf("run %d is planned, not started; mark tickets first once it runs: %w", r.ID, api.ErrConflict)
	}
	ok, _, err := continuable(ctx, b.st, r)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("run %d is %s and cannot be continued, so it starts no ticket first: %w", r.ID, r.State, api.ErrConflict)
	}
	return nil
}

// inRun reports whether key is one of run r's tickets: recorded in it, in
// its plan, or added to it by hand.
func (b *backend) inRun(ctx context.Context, r store.Run, key string) (bool, error) {
	if _, err := b.st.GetTicket(ctx, r.ID, key); err == nil {
		return true, nil
	}
	p, planned, err := b.runPlan(ctx, r.ID)
	if err != nil {
		return false, err
	}
	if planned && slices.Contains(p.Keys(), key) {
		return true, nil
	}
	added, err := b.st.ListSubjectEvents(ctx, r.ID, key, scheduler.EventTicketAdded)
	if err != nil {
		return false, err //nolint:wrapcheck // store errors say what failed
	}
	return len(added) > 0, nil
}

// recordFirst records an event of kind for each key, by who.
func (b *backend) recordFirst(ctx context.Context, runID int64, kind string, keys []string, by string) error {
	for _, key := range keys {
		if err := b.event(ctx, runID, kind, key, by); err != nil {
			return err
		}
	}
	return nil
}

// firstMarks are the tickets marked first in run runID.
func (b *backend) firstMarks(ctx context.Context, runID int64) (map[string]bool, error) {
	evs, err := b.st.ListKindEvents(ctx, runID, scheduler.EventTicketFirst, scheduler.EventTicketFirstCleared)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	return scheduler.FirstMarks(evs), nil
}

// withFirst is ts with each ticket marked first in run runID saying so.
func (b *backend) withFirst(ctx context.Context, runID int64, ts []api.Ticket) ([]api.Ticket, error) {
	marks, err := b.firstMarks(ctx, runID)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		ts[i].First = marks[ts[i].Key]
	}
	return ts, nil
}

// firstText is the line afm status gives on the tickets marked first, ""
// with none.
func firstText(marks map[string]bool) string {
	if len(marks) == 0 {
		return ""
	}
	return fmt.Sprintf("\nFirst: %s (each takes the next free builder ahead of the rest of the run; afm first --clear takes the mark off)\n",
		strings.Join(slices.Sorted(maps.Keys(marks)), ", "))
}
