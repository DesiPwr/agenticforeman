package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// afm merge --stop-running asks the run to stop the round running on the
// ticket: the run stops its builder, records that it did, and hands the
// ticket back on its pull request, which is done once it merges. It is not
// sent back to the queue as an interrupted ticket is, and nothing more is
// pushed or opened.
func TestAMergeStopEndsTheRunningFixRound(t *testing.T) {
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

	asked := askMergeStop(ctx, t, r, "DEV-1", "CI fix round 1")
	stopped := waitStopped(ctx, t, r)
	if stopped.Asked != asked || !stopped.Stopped || stopped.By != "naresh" || stopped.Running != "CI fix round 1" {
		t.Errorf("stopped = %+v, want asked %d, stopped, by naresh, CI fix round 1", stopped, asked)
	}
	if n := r.builder.turnsCancelled(); n != 1 {
		t.Errorf("builder turns cancelled = %d, want the fix round's 1", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateReview || tk.PR != 1 {
		t.Errorf("DEV-1 = %s with pull request %d once stopped, want review with 1", tk.State, tk.PR)
	}

	repo.gh.merge(t, "DEV-1")
	repo.gh.fail("")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertMergedOnce(t, r, repo, "DEV-1")
}

// askMergeStop asks the run to stop what runs on key, as afm merge
// --stop-running does, and returns the request's event ID.
func askMergeStop(ctx context.Context, t *testing.T, r *rig, key, running string) int64 {
	t.Helper()
	body, err := json.Marshal(MergeStop{By: "naresh", Running: running})
	if err != nil {
		t.Fatal(err)
	}
	asked, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventMergeStopAsked, Subject: key, Body: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	return asked.ID
}

// waitStopped waits for the run's first answer to a merge stop.
func waitStopped(ctx context.Context, t *testing.T, r *rig) MergeStop {
	t.Helper()
	var stopped MergeStop
	waitLong(t, "the run says it stopped the round", func() bool {
		evs, err := r.store.ListKindEvents(ctx, r.runID, EventStoppedForMerge)
		return err == nil && len(evs) > 0 && json.Unmarshal([]byte(evs[0].Body), &stopped) == nil
	})
	return stopped
}

// assertMergedOnce checks key is done on its one pull request, Done in
// the tracker, and the tracker was never told it was interrupted.
func assertMergedOnce(t *testing.T, r *rig, repo *realRepo, key string) {
	t.Helper()
	if tk := r.ticket(t, key); tk.State != StateDone {
		t.Errorf("%s = %s, want done", key, tk.State)
	}
	if n := repo.gh.count(); n != 1 {
		t.Errorf("pull requests opened = %d, want 1", n)
	}
	if st := r.tracker.stateOf(key); st != "Done" {
		t.Errorf("%s in Linear = %s, want Done", key, st)
	}
	if slices.ContainsFunc(r.tracker.commentsOn(key), func(c string) bool { return strings.Contains(c, "afm stopped before finishing") }) {
		t.Errorf("the tracker was told the ticket was interrupted: %v", r.tracker.commentsOn(key))
	}
}

func TestRunningOnSaysWhatRunsOnAnOpenPullRequest(t *testing.T) {
	running, stopped := store.Run{State: store.RunRunning}, store.Run{State: store.RunStopped}
	fixing := []store.Event{{Kind: EventCIFailed}, {Kind: EventCIFixRound}, {Kind: EventCIFailed}, {Kind: EventCIFixRound}}
	tests := []struct {
		name string
		run  store.Run
		t    store.Ticket
		evs  []store.Event
		want string
	}{
		{"a CI fix round", running, store.Ticket{State: StateBuilding, PR: 5}, fixing, "CI fix round 2"},
		{"another turn", running, store.Ticket{State: StateBuilding, PR: 5}, []store.Event{{Kind: EventCIPassed}}, "a builder turn or the review gate"},
		{"in review", running, store.Ticket{State: StateReview, PR: 5}, fixing, ""},
		{"no pull request yet", running, store.Ticket{State: StateBuilding}, nil, ""},
		{"a stopped run", stopped, store.Ticket{State: StateBuilding, PR: 5}, fixing, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RunningOn(tt.run, tt.t, tt.evs); got != tt.want {
				t.Errorf("RunningOn = %q, want %q", got, tt.want)
			}
		})
	}
}

// A merge stop that finds nothing running says so at once, so afm merge
// does not wait on it.
func TestAMergeStopWithNothingRunningSaysSo(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	r := newRig(t)
	body, err := json.Marshal(MergeStop{By: "naresh", Running: "a builder turn or the review gate"})
	if err != nil {
		t.Fatal(err)
	}
	asked, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventMergeStopAsked, Subject: "DEV-9", Body: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	s := r.scheduler(t, 1)
	l := newLoop()
	s.takeMergeStops(ctx, l)
	s.takeMergeStops(ctx, l)
	evs, err := r.store.ListKindEvents(ctx, r.runID, EventStoppedForMerge)
	if err != nil {
		t.Fatal(err)
	}
	var got MergeStop
	if len(evs) != 1 || json.Unmarshal([]byte(evs[0].Body), &got) != nil || got.Asked != asked.ID || got.Stopped {
		t.Fatalf("stopped events = %+v, want one for %d saying nothing was stopped", evs, asked.ID)
	}
}
