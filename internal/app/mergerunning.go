package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// defaultStopWait is how long afm merge --stop-running waits for the run to
// stop what runs on the ticket: a few of its polls, and a builder ending.
const defaultStopWait = 2 * time.Minute

// stopPoll is how often afm merge --stop-running reads whether the run
// has stopped it.
const stopPoll = 200 * time.Millisecond

// runningOn says what afm runs on o's pull request now, empty when nothing.
// A read that fails says nothing runs: the merge re-checks the
// pull request itself, and a round that ends after it merged opens no other.
func (b *backend) runningOn(ctx context.Context, o openPR) string {
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, scheduler.CIEventKinds...)
	if err != nil {
		b.cfg.Log.Warn("read what runs on a ticket before its merge", "ticket", o.ticket.Key, "err", err)
	}
	return scheduler.RunningOn(o.run, o.ticket, evs)
}

// runningWait is what a pull request waits on while running runs on it.
func runningWait(key string, pr int, running string) string {
	return fmt.Sprintf("%s is running on %s's pull request #%d: wait for it to finish, or merge anyway with afm merge %s --stop-running, "+
		"which stops it first", running, key, pr, key)
}

// refuseRunning refuses a merge while running runs on o's pull request.
func refuseRunning(o openPR, running string) error {
	return fmt.Errorf("%w: %s", api.ErrConflict, runningWait(o.ticket.Key, o.ticket.PR, running))
}

// settleRunning refuses a merge of o while afm runs a round on it, unless
// the person asked for that to stop first with o.StopRunning: then the run
// stops it, and o's ticket is read again as it left it.
func (b *backend) settleRunning(ctx context.Context, o *openPR, opts api.MergeOptions) error {
	running := b.runningOn(ctx, *o)
	if running == "" {
		return nil
	}
	if !opts.StopRunning {
		return refuseRunning(*o, running)
	}
	if err := b.stopRunning(ctx, *o, running, opts.By); err != nil {
		return err
	}
	t, err := b.st.GetTicket(ctx, o.run.ID, o.ticket.Key)
	if err != nil {
		return apiErr(err)
	}
	o.ticket = t
	return nil
}

// stopRunning asks o's run to stop running so its pull request can merge,
// and waits until the run says it has: the run's answer records the stop.
func (b *backend) stopRunning(ctx context.Context, o openPR, running, by string) error {
	body, err := json.Marshal(scheduler.MergeStop{By: by, Running: running})
	if err != nil {
		return fmt.Errorf("encode the stop of %s: %w", o.ticket.Key, err)
	}
	asked, err := b.st.AppendEvent(ctx, store.Event{RunID: o.run.ID, Kind: scheduler.EventMergeStopAsked, Subject: o.ticket.Key, Body: string(body)})
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	wait := cmp.Or(b.cfg.StopWait, defaultStopWait)
	deadline := time.Now().Add(wait)
	for {
		stopped, err := b.stoppedFor(ctx, o, asked.ID)
		if err != nil || stopped {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: run %d was asked to stop the %s on %s and has not stopped it within %s; nothing merged: "+
				"try again once it has, or, if run %d no longer runs, afm stop --run %d first",
				api.ErrConflict, o.run.ID, running, o.ticket.Key, wait, o.run.ID, o.run.ID)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for run %d to stop the %s on %s: %w", o.run.ID, running, o.ticket.Key, ctx.Err())
		case <-time.After(stopPoll):
		}
	}
}

// stoppedFor reports whether o's run answered the merge stop asked.
func (b *backend) stoppedFor(ctx context.Context, o openPR, asked int64) (bool, error) {
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, scheduler.EventStoppedForMerge)
	if err != nil {
		return false, err //nolint:wrapcheck // store errors say what failed
	}
	for _, e := range evs {
		var m scheduler.MergeStop
		if json.Unmarshal([]byte(e.Body), &m) == nil && m.Asked == asked {
			return true, nil
		}
	}
	return false, nil
}
