//go:build integration

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A run over two real repos, o/api and o/web, each a clone of its own bare
// remote: DEV-1 in o/api produces the API contract, DEV-2 in o/web consumes
// it. The contract frozen in o/api starts DEV-2 in o/web while DEV-1 is
// still building; each ticket is built in a real worktree of its own repo,
// pushed to its own remote, opened as a pull request on its own (fake)
// GitHub, waits for that repo's CI, and is done once a person merges it
// there. Only the agents, Linear and GitHub's API are faked. The real repos
// and fake GitHub are in realgit_test.go.
func TestTwoRepoRunEndToEnd(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	api, web := newRealRepo(t, "o/api"), newRealRepo(t, "o/web")
	r := newRig(t, "DEV-1", "DEV-2")
	run, err := r.store.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID, r.repos = run.ID, map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"}
	saveBackendAPI(t, r)

	const contract = "GET /tickets returns [{id, title}]\n"
	r.builder.onStart = func(key string) { r.buildFor(t, key, api, web, contract) }
	release := make(chan struct{})
	r.builder.hold = true
	r.builder.release = release

	s := r.realScheduler(t, api, web)
	done := runAsync(ctx, s)

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want the o/api producer", got)
	}
	select {
	case key := <-r.builder.startedCh:
		if key != "DEV-2" {
			t.Fatalf("second build = %s, want the o/web consumer", key)
		}
	case <-time.After(waitLimit):
		t.Fatal("the o/web consumer did not start once o/api froze the contract")
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateBuilding {
		t.Errorf("DEV-1 = %s when DEV-2 started, want still building", tk.State)
	}
	close(release)

	waitLong(t, "both pull requests open", func() bool { return api.gh.opened("DEV-1") && web.gh.opened("DEV-2") })
	if api.gh.opened("DEV-2") || web.gh.opened("DEV-1") {
		t.Fatal("a ticket's pull request opened in the other repo")
	}
	waitLong(t, "each repo's CI read", func() bool { return api.gh.reads() > 0 && web.gh.reads() > 0 })
	waitLong(t, "CI passed on both", func() bool { return r.hasEvent(t, "DEV-1", EventCIPassed) && r.hasEvent(t, "DEV-2", EventCIPassed) })

	web.gh.merge(t, "DEV-2")
	waitLong(t, "DEV-2 done", func() bool { return r.ticket(t, "DEV-2").State == StateDone })
	if tk := r.ticket(t, "DEV-1"); tk.State != StateReview {
		t.Errorf("DEV-1 = %s once DEV-2 merged in o/web, want still in review", tk.State)
	}
	api.gh.merge(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertShipped(t, r, api, "DEV-1", "docs/contracts/api.md", contract)
	assertShipped(t, r, web, "DEV-2", "web/tickets.txt", "uses "+contract)
}

// realScheduler is the rig's scheduler with o/api's real pieces as its own
// and o/web's as a lane.
func (r *rig) realScheduler(t *testing.T, api, web *realRepo) *Scheduler {
	t.Helper()
	s, err := New(Deps{
		Tracker: r.tracker, Sandboxes: api.sbx, Bases: api.sbx, Builder: r.builder, Gate: r.gate,
		Shipper: api.publisher(t, r.tracker), CI: api.gh, Store: r.store, Surfaces: r.store,
		Lanes: map[string]Lane{"o/web": {Sandboxes: web.sbx, Bases: web.sbx, Gate: r.gate,
			Shipper: web.publisher(t, r.tracker), CI: web.gh, Base: "origin/main"}},
	}, Config{
		RunID: r.runID, Query: tracker.Query{Team: "DEV", Project: "E", State: "Todo"},
		Pools:        Pools{Builder: Pool{Min: 2, Max: 2}, QA: Pool{Min: 1, Max: 2}, Reviewer: Pool{Min: 1, Max: 1}, MaxAgents: 5},
		PollInterval: 20 * time.Millisecond, InProgressState: "In Progress", Base: "origin/main", TicketRepos: r.repos,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// saveBackendAPI adds o/api's api surface, produced by DEV-1 and consumed
// by DEV-2.
func saveBackendAPI(t *testing.T, r *rig) {
	t.Helper()
	ctx := context.Background()
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Repo: "o/api", Name: "api", Paths: []string{"docs/contracts/"},
		Contract: "docs/contracts/api.md"}); err != nil {
		t.Fatal(err)
	}
	for key, rel := range map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: key, Repo: "o/api", Surface: "api", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
}

// buildFor does a builder's work in the ticket's real worktree, as its
// first edits: the producer writes the contract, commits it, and has it
// frozen through the store as the hub and architect would; the consumer
// commits code using it. It runs on the scheduler's goroutine, so it
// reports with t.Error, never t.Fatal.
func (r *rig) buildFor(t *testing.T, key string, api, web *realRepo, contract string) {
	ctx := context.Background()
	switch key {
	case "DEV-1":
		err := commitIn(worktreeOf(api, key), "docs/contracts/api.md", contract, "feat(api): tickets API (DEV-1)")
		if err == nil {
			_, err = r.store.ProposeContract(ctx, r.runID, "o/api:api", "builder-DEV-1", contract)
		}
		if err == nil {
			err = r.store.FreezeContract(ctx, r.runID, "o/api:api", 1)
		}
		if err != nil {
			t.Errorf("build DEV-1: %v", err)
		}
	case "DEV-2":
		if err := commitIn(worktreeOf(web, key), "web/tickets.txt", "uses "+contract, "feat(web): tickets page (DEV-2)"); err != nil {
			t.Errorf("build DEV-2: %v", err)
		}
	}
}

// assertShipped checks the ticket's work is on its repo's main on the
// remote, its worktree and branch are gone, and Linear has it Done.
func assertShipped(t *testing.T, r *rig, rr *realRepo, key, file, want string) {
	t.Helper()
	if got := git(t, rr.remote, "show", "main:"+file); got != strings.TrimSpace(want) {
		t.Errorf("%s main:%s = %q, want %q", rr.name, file, got, want)
	}
	if tk := r.ticket(t, key); tk.State != StateDone {
		t.Errorf("%s = %s, want done", key, tk.State)
	}
	if st := r.tracker.stateOf(key); st != "Done" {
		t.Errorf("%s in Linear = %s, want Done", key, st)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(rr.clone), "wt", strings.ToLower(key))); err == nil {
		t.Errorf("%s's worktree is still there after it merged", key)
	}
	if out := git(t, rr.clone, "branch", "--list", "*"+strings.ToLower(key)+"*"); out != "" {
		t.Errorf("%s's branch is still in %s: %s", key, rr.name, out)
	}
}
