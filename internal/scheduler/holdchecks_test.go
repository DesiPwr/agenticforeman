package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// A ticket is held for its checks from the run taking the operator's hold
// until a resume ends it; an ask the run has not taken holds nothing yet.
func TestOperatorHoldSaysWhoHoldsTheTicketNow(t *testing.T) {
	hold := HoldAsked{By: "naresh", Reason: "wrong approach"}
	tests := []struct {
		name   string
		events []string
		state  string
		held   bool
	}{
		{name: "never held", state: StateBuilding},
		{name: "asked, not yet taken", events: []string{EventHoldAsked}, state: StateBuilding},
		{name: "taken while it builds", events: []string{EventHoldAsked, EventHeldByOperator}, state: StateBuilding, held: true},
		{name: "taken and held", events: []string{EventHoldAsked, EventHeldByOperator}, state: StateHeld, held: true},
		{name: "resumed, not yet built", events: []string{EventHoldAsked, EventHeldByOperator}, state: StateResumed},
		{name: "resumed and building", events: []string{EventHoldAsked, EventHeldByOperator, EventResumed}, state: StateBuilding},
		{name: "held again after a resume", events: []string{EventHeldByOperator, EventResumed, EventHeldByOperator}, state: StateBuilding, held: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, held := operatorHoldAfter(t, hold, tt.state, tt.events)
			if held != tt.held || (held && h.By != "naresh") {
				t.Errorf("OperatorHold = %+v, %v; want held %v by naresh", h, held, tt.held)
			}
		})
	}
}

// operatorHoldAfter is OperatorHold of DEV-1, in state, after events about
// it, each with hold as its body.
func operatorHoldAfter(t *testing.T, hold HoldAsked, state string, events []string) (HoldAsked, bool) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	run, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: "DEV-1", State: state}); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(hold)
	for _, kind := range events {
		if _, err := st.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: kind, Subject: "DEV-1", Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
	h, held, err := OperatorHold(ctx, st, run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	return h, held
}

// afm hold of a ticket in a round on its open pull request stops the round
// as a building ticket's build is stopped: its builder turn ends and it is
// held, keeping its pull request, rather than sent back as interrupted.
func TestHoldingATicketInAFixRoundStopsTheRound(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	repo := newRealRepo(t, "o/api")
	r := newRig(t, "DEV-1")
	run, err := r.store.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID = run.ID
	r.builder.onStart = func(key string) {
		if err := commitIn(worktreeOf(repo, key), "app.txt", "v1\n", "feat(app): first cut (DEV-1)"); err != nil {
			t.Errorf("build %s: %v", key, err)
		}
	}
	never, resumed := make(chan struct{}), make(chan struct{}, 1)
	defer close(never)
	r.builder.resumeHold = never
	r.builder.onResume = func(string) { resumed <- struct{}{} }
	done := runAsync(ctx, oneRepoScheduler(t, r, repo))

	waitLong(t, "the pull request ready, its CI passed", func() bool { return r.hasEvent(t, "DEV-1", EventCIPassed) })
	repo.gh.fail("criterion: the page renders")
	select {
	case <-resumed:
	case <-time.After(waitLimit):
		t.Fatal("the fix round's builder never started")
	}

	askHold(t, r, "DEV-1", "wrong approach")
	isHeldByOperator(t, r, "DEV-1", "wrong approach")
	if n := r.builder.turnsCancelled(); n != 1 {
		t.Errorf("builder turns cancelled = %d, want the fix round's 1", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.PR != 1 {
		t.Errorf("DEV-1 held with pull request %d, want 1 kept", tk.PR)
	}
	if _, held, err := OperatorHold(ctx, r.store, r.runID, "DEV-1"); err != nil || !held {
		t.Errorf("OperatorHold = %v (%v), want the round's checks held", held, err)
	}
	cs := r.tracker.commentsOn("DEV-1")
	if slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, "afm stopped before finishing") }) {
		t.Errorf("the tracker was told the ticket was interrupted: %v", cs)
	}
	if len(cs) == 0 || !strings.Contains(cs[len(cs)-1], "wrong approach") {
		t.Errorf("comments on DEV-1 = %q, want one saying who held it and why", cs)
	}
	cancel()
	_ = finish(t, done)
}
