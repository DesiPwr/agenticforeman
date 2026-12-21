package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// filingItemID is the inbox id of run runID's stopped tracker filing.
func filingItemID(runID int64) string {
	return fmt.Sprintf("%d:%s", runID, scheduler.TrackerFilingSubject)
}

// filingState is run runID's tracker filing as its events say now.
func (b *backend) filingState(ctx context.Context, runID int64) (scheduler.FilingState, error) {
	evs, err := b.st.ListKindEvents(ctx, runID, scheduler.TrackerFilingKinds...)
	if err != nil {
		return scheduler.FilingState{}, err //nolint:wrapcheck // store errors say what failed
	}
	return scheduler.TrackerFilingState(evs, b.now()), nil
}

// filingItems is the item saying run r stopped filing tracker tickets at
// the hourly cap, while it is stopped; none otherwise. Dismissing it lets
// the run file again.
func (b *backend) filingItems(ctx context.Context, r store.Run) ([]api.InboxItem, error) {
	st, err := b.filingState(ctx, r.ID)
	if err != nil || !st.Stopped {
		return nil, err
	}
	text := fmt.Sprintf("run %d stopped filing tickets in the tracker at %s: it filed more than %d in an hour. "+
		"Check the tracker for duplicates, then dismiss this to let it file again",
		r.ID, st.StoppedAt.Local().Format("15:04"), scheduler.TrackerFilingCap)
	return []api.InboxItem{{ID: filingItemID(r.ID), Kind: "tracker", Subject: "tracker", RunID: r.ID, Text: text,
		Reason: fmt.Sprintf("more than %d tickets filed in an hour", scheduler.TrackerFilingCap)}}, nil
}

// clearFiling lets run runID file tracker tickets again, as a person
// dismissing its stopped filing does. One not stopped is a conflict.
func (b *backend) clearFiling(ctx context.Context, runID int64, o api.DismissOptions) (api.DismissResult, error) {
	st, err := b.filingState(ctx, runID)
	if err != nil {
		return api.DismissResult{}, err
	}
	if !st.Stopped {
		return api.DismissResult{}, fmt.Errorf("run %d's tracker filing is not stopped: %w", runID, api.ErrConflict)
	}
	body, err := json.Marshal(map[string]string{"by": o.By, "reason": o.Reason})
	if err != nil {
		return api.DismissResult{}, fmt.Errorf("clear run %d's tracker filing: %w", runID, err)
	}
	if _, err := b.st.AppendEvent(ctx, store.Event{RunID: runID, Kind: scheduler.EventTrackerFilingCleared,
		Subject: scheduler.TrackerFilingSubject, Body: string(body)}); err != nil {
		return api.DismissResult{}, err //nolint:wrapcheck // store errors say what failed
	}
	b.cfg.Log.Info("tracker filing cleared", "run", runID, "by", o.By, "reason", o.Reason)
	return api.DismissResult{ID: filingItemID(runID), RunID: runID, By: o.By, Reason: o.Reason}, nil
}
