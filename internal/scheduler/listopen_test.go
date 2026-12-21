package scheduler

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/linear/lineartest"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A run of picked tickets lists only those it has not finished: a done
// ticket is not read again every poll.
func TestAPollListsOnlyTheRunsOpenTickets(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	var keys, open []string
	for n := 1; n <= 150; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		keys = append(keys, key)
		state := StateDone
		if n > 140 {
			state = StateQueued
			open = append(open, key)
		}
		if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: key, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	s := r.scheduler(t, 1)
	s.cfg.Query.Keys = keys

	if got := s.listQuery(ctx).Keys; !slices.Equal(got, open) {
		t.Errorf("listed keys = %v, want the 10 open ones", got)
	}
	if err := s.launchReady(ctx, newLoop()); err != nil {
		t.Fatalf("launchReady: %v", err)
	}
	if got := r.tracker.lastQuery().Keys; !slices.Equal(got, open) {
		t.Errorf("the poll listed %d keys, want only the 10 open ones", len(got))
	}
}

// The Linear calls an hour of a run's polls makes, measured with a real
// Linear client: a run of 150 picked tickets, 140 done and 10 open, polled
// every minute. Each open ticket's own read was a call before the batched read (150
// a poll, 9,000 an hour); now the open ones are one batched read.
func TestAnHourOfPollsOfALargeRunStaysWellUnderLinearsAllowance(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	status := map[string]string{}
	var keys []string
	for n := 1; n <= 150; n++ {
		key := fmt.Sprintf("DEV-%d", n)
		keys = append(keys, key)
		state, tracked := StateDone, "Done"
		if n > 140 {
			// Open, but being built elsewhere, so the poll starts nothing.
			state, tracked = StateQueued, "In Progress"
		}
		status[key] = tracked
		if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: key, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	srv, client := lineartest.New(t, status)
	s := r.scheduler(t, 1)
	s.d.Tracker = client
	s.cfg.Query.Keys = keys

	l := newLoop()
	for range 60 {
		if err := s.launchReady(ctx, l); err != nil {
			t.Fatalf("launchReady: %v", err)
		}
	}
	t.Logf("an hour of polls of a 150-ticket run with 10 open: %d Linear calls %v", srv.Calls(), srv.Ops())
	if got := srv.Calls(); got > 60 {
		t.Errorf("an hour of polls made %d Linear calls, want one a poll (60)", got)
	}
}

// A run that finished every picked ticket still lists something, so the
// tracker is never asked for a keyed list of nothing, which reads as a
// project listing.
func TestAPollOfAFinishedRunListsNoKeys(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateDone}); err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	s.cfg.Query.Keys = []string{"DEV-1"}
	q := s.listQuery(ctx)
	if !q.Keyed() {
		t.Errorf("listQuery = %+v, want it still keyed", q)
	}
}

// A project run lists the project, whatever it finished.
func TestAPollOfAProjectRunIsUnchanged(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	s := r.scheduler(t, 1)
	if q := s.listQuery(ctx); q.Keyed() || q.Project != s.cfg.Query.Project {
		t.Errorf("listQuery = %+v, want the run's project query", q)
	}
}
