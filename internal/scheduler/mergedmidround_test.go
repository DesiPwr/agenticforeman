package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket's pull request was ready, a CI fix round started, a person
// merged the pull request while the round ran, and when the round finished
// afm opened a second, empty pull request for the ticket. Here the same
// order runs on a real repo and worktree, with fake GitHub: once the round ends the ticket is done, Linear has it Done, and
// no second pull request was opened.
func TestARoundEndingAfterItsPullRequestMergedOpensNoOther(t *testing.T) {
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
	// The fix round's builder runs until the test lets it finish, as the
	// builder's make e2e ran on 13 Dec while the merge happened.
	resumed, finishRound := make(chan struct{}, 1), make(chan struct{})
	r.builder.onResume = func(key string) {
		resumed <- struct{}{}
		select {
		case <-finishRound:
		case <-time.After(waitLimit):
			t.Errorf("%s's fix round was never let finish", key)
		}
		if err := commitIn(worktreeOf(repo, key), "app.txt", "v2\n", "fix(app): what CI found (DEV-1)"); err != nil {
			t.Errorf("fix %s: %v", key, err)
		}
	}
	done := runAsync(ctx, oneRepoScheduler(t, r, repo))

	waitLong(t, "the pull request ready, its CI passed", func() bool { return r.hasEvent(t, "DEV-1", EventCIPassed) })
	repo.gh.fail("criterion: the page renders")
	waitLong(t, "a CI fix round", func() bool { return r.hasEvent(t, "DEV-1", EventCIFixRound) })
	select {
	case <-resumed:
	case <-time.After(waitLimit):
		t.Fatal("the fix round's builder never started")
	}
	repo.gh.merge(t, "DEV-1")
	repo.gh.fail("")
	close(finishRound)

	waitLong(t, "the ticket done or a second pull request", func() bool {
		return r.ticket(t, "DEV-1").State == StateDone || repo.gh.count() > 1
	})
	if n := repo.gh.count(); n != 1 {
		t.Fatalf("pull requests opened = %d, want 1: the round opened another after the first merged", n)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != 1 {
		t.Errorf("DEV-1 = %s with pull request %d, want done with 1", tk.State, tk.PR)
	}
	if st := r.tracker.stateOf("DEV-1"); st != "Done" {
		t.Errorf("DEV-1 in Linear = %s, want Done", st)
	}
	if !r.hasEvent(t, "DEV-1", EventEndedOnMerge) {
		t.Errorf("no %s event says why the round pushed nothing", EventEndedOnMerge)
	}
}

// oneRepoScheduler is the rig's scheduler over one real repo.
func oneRepoScheduler(t *testing.T, r *rig, repo *realRepo) *Scheduler {
	t.Helper()
	s, err := New(Deps{
		Tracker: r.tracker, Sandboxes: repo.sbx, Bases: repo.sbx, Builder: r.builder, Gate: r.gate,
		Shipper: repo.publisher(t, r.tracker), CI: repo.gh, Store: r.store, Surfaces: r.store,
	}, Config{
		RunID: r.runID, Query: tracker.Query{Team: "DEV", Project: "E", State: "Todo"},
		Pools:        Pools{Builder: Pool{Min: 1, Max: 1}, QA: Pool{Min: 1, Max: 2}, Reviewer: Pool{Min: 1, Max: 1}, MaxAgents: 4},
		PollInterval: 20 * time.Millisecond, InProgressState: "In Progress", Base: "origin/main",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}
