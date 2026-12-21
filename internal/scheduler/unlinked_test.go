package scheduler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// blockedInPlan is a run where DEV-2's plan waits for DEV-1, as its
// tracker link said at planning, DEV-1 is building, and the tracker then
// lists DEV-2 ready with links, unlinked or still linked to DEV-1.
func blockedInPlan(t *testing.T, unlink bool) (*rig, *Scheduler, chan error) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.tracker.block(readyTicket("DEV-2"), "DEV-1")
	r.tracker.link("DEV-2", "DEV-1")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}}}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SavePlan(context.Background(), r.runID, string(body)); err != nil {
		t.Fatal(err)
	}
	r.builder.hold = true
	s := r.planned(t, 2, p)
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	if unlink {
		r.tracker.link("DEV-2")
	}
	r.tracker.unblock("DEV-2")
	return r, s, done
}

// A planned blocker whose tracker link is
// removed no longer holds the ticket, at the next poll, without the ticket
// leaving the plan. The run's saved plan drops it too, so the merge line
// and afm merge, which read it, no longer merge the ticket after it.
func TestAPlannedBlockerWhoseLinkIsRemovedNoLongerHoldsTheTicket(t *testing.T) {
	t.Parallel()
	r, s, done := blockedInPlan(t, true)
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2", got)
	}
	if now := s.planNow(); !now.Planned("DEV-2") || len(now.WaitsFor("DEV-2")) != 0 {
		t.Errorf("DEV-2 planned %v, waits for %q; want it kept in the plan, waiting for nothing", now.Planned("DEV-2"), now.WaitsFor("DEV-2"))
	}
	saved, err := r.store.GetPlan(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := plan.Load(saved.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := merge.PlanProducers(sp)("DEV-2"); len(got) != 0 {
		t.Errorf("the saved plan merges DEV-2 after %+v, want after nothing", got)
	}
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, store.EventBlockerUnlinked)
	if err != nil || len(evs) != 1 || evs[0].Subject != "DEV-2 DEV-1" {
		t.Errorf("unlinked events = %+v, %v; want one for DEV-2's link to DEV-1", evs, err)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The control: a planned blocker still linked, finished in the tracker but
// not merged, still holds the ticket until it merges.
func TestAPlannedBlockerStillLinkedHoldsTheTicketUntilItMerges(t *testing.T) {
	t.Parallel()
	r, _, done := blockedInPlan(t, false)
	waitFor(t, "DEV-2 waiting for DEV-1 to merge", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-2")
		return err == nil && tk.Waits == MergeWaitText([]string{"DEV-1"})
	})
	passes(t, r, 3)
	if n := len(r.builder.startedCh); n != 0 {
		t.Errorf("%d more builds started, want DEV-2 still waiting for DEV-1", n)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
