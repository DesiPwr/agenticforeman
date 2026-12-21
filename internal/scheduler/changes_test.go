package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// apiFrozenV1 makes keys consumers of api, which DEV-9 (not in this run's
// tracker) produces, and freezes api v1.
func (r *rig) apiFrozenV1(t *testing.T, keys ...string) {
	t.Helper()
	ctx := context.Background()
	links := map[string]string{"DEV-9": store.RelProduces}
	for _, k := range keys {
		links[k] = store.RelConsumes
	}
	r.apiSurface(t, links)
	cv, err := r.store.ProposeContract(ctx, r.runID, "api", hub.BuilderName("DEV-9"), "GET /api\nid int\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", cv.Version); err != nil {
		t.Fatal(err)
	}
}

// freezeV2 publishes api v2 through the hub, as an accepted change request
// does, which pauses every consumer.
func (r *rig) freezeV2(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.store.ProposeContract(ctx, r.runID, "api", hub.RoleArchitect, "GET /api\nid int\ntotal int\n"); err != nil {
		t.Fatal(err)
	}
	srv, err := hub.New(r.store, hub.Identity{RunID: r.runID, Role: hub.RoleArchitect, Agent: hub.RoleArchitect})
	if err != nil {
		t.Fatal(err)
	}
	if res := srv.Call(ctx, "contract_freeze", json.RawMessage(`{"surface":"api","version":2}`)); res.IsError {
		t.Fatalf("contract_freeze: %s", res.Text())
	}
}

// ackPausesOnResume makes each resumed builder acknowledge its pauses, as
// one that adapted to the new version would.
func (r *rig) ackPausesOnResume(t *testing.T) {
	t.Helper()
	r.builder.onResume = func(key string) {
		ctx := context.Background()
		ps, err := r.store.OpenPauses(ctx, r.runID, key)
		if err != nil {
			t.Error(err)
			return
		}
		for _, p := range ps {
			if err := r.store.MarkRead(ctx, r.runID, p.MessageID); err != nil {
				t.Error(err)
			}
		}
	}
}

// inReview reports whether key is recorded in review, false while it is not
// recorded at all.
func (r *rig) inReview(key string) bool {
	tk, err := r.store.GetTicket(context.Background(), r.runID, key)
	return err == nil && tk.State == StateReview
}

func (r *rig) changeState(t *testing.T, key string) string {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, hub.ContractChangeEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return hub.ContractChangeState(evs)
}

func TestAChangeRequestIsPutToTheArchitect(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.apiFrozenV1(t, "DEV-1")
	r.builder.onStart = func(key string) {
		_, err := r.store.RequestContractChange(context.Background(), store.ContractChange{RunID: r.runID, Surface: "api",
			TicketKey: key, Agent: hub.BuilderName(key), FromVersion: 1, Change: "add total", Reason: "the page shows it"})
		if err != nil {
			t.Error(err)
		}
	}
	a := &fakeArchitect{refuse: "sum the rows"}
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := a.seenChanges()
	if len(got) != 1 || got[0].Change.Change != "add total" || got[0].Ticket.Title != "Title DEV-1" ||
		len(got[0].Consumers) != 1 || got[0].Consumers[0].Key != "DEV-1" {
		t.Fatalf("change requests put = %+v, want DEV-1's, with its ticket and the consumers", got)
	}
	pending, _ := r.store.PendingContractChanges(context.Background(), r.runID)
	if len(pending) != 0 {
		t.Errorf("pending = %+v, want none once decided", pending)
	}
}

// Every wait here is on the state it checks, guarded only by waitLimit. It
// failed once on CI when waitFor gave up after a fixed 5s and one
// slow step under the race detector on a busy runner took longer.
func TestConsumersWithOpenPullRequestsGoBackToBuildingOnV2(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.apiFrozenV1(t, "DEV-1", "DEV-2")
	r.ackPausesOnResume(t)
	done := runAsync(context.Background(), r.scheduler(t, 2))
	waitFor(t, "both pull requests open", func() bool {
		return r.inReview("DEV-1") && r.inReview("DEV-2")
	})

	r.freezeV2(t)
	waitFor(t, "both rebuilt and pushed again", func() bool { return r.publishes("DEV-1") == 2 && r.publishes("DEV-2") == 2 })

	prompts := r.resumes()
	if len(prompts) != 2 {
		t.Fatalf("resumes = %q, want one per consumer", prompts)
	}
	for _, p := range prompts {
		for _, want := range []string{"pull request", "v1 to v2", "+ total int", "ack", "Never push"} {
			if !strings.Contains(p, want) {
				t.Errorf("rebuild prompt %q does not name %q", p, want)
			}
		}
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		// Republished, the rebuild is finished work: the state says so.
		waitFor(t, key+" rebuilt", func() bool { return r.changeState(t, key) == "rebuilt" })
		waitFor(t, key+" back in review", func() bool { return r.inReview(key) })
		r.personMerges(t, key)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	if r.gate.runs["DEV-1"] != 2 || r.gate.runs["DEV-2"] != 2 {
		t.Errorf("reviews = %v, want each rebuild reviewed again", r.gate.runs)
	}
}

func TestARebuildThatLeavesThePauseOpenStalls(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	r.apiFrozenV1(t, "DEV-1")
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitFor(t, "pull request open", func() bool { return r.inReview("DEV-1") })
	r.freezeV2(t)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("state = %q, want stalled: the builder never acknowledged v2", got)
	}
	if c := r.tracker.commentsOn("DEV-1"); len(c) == 0 || !strings.Contains(c[len(c)-1], "acknowledge") {
		t.Errorf("comments = %q, want the stall to say the pause was not acknowledged", c)
	}
	if got := r.changeState(t, "DEV-1"); got != "rebuild_stopped" {
		t.Errorf("contract change state = %q, want rebuild_stopped: the rebuild ended", got)
	}
}
