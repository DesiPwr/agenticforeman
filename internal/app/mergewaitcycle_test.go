package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// screen is the plan where DEV-28 and DEV-31 share the screen surface.
func screen(k string) plan.Ticket {
	t := plan.Ticket{Key: k}
	if k == "DEV-28" || k == "DEV-31" {
		t.Produces = []string{"screen"}
	}
	return t
}

// A ticket held waiting for another to merge never holds that one in the
// merge line: DEV-28, built first, shares a surface with DEV-31 and has no
// pull request because it waits for DEV-31 to merge, so DEV-31's green
// pull request is next and merges, and the event log says why.
func TestInOrderATicketWaitingForAMergeNeverHoldsIt(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, screen, nil, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateQueued, Waits: "waiting for DEV-31 to merge"})
	h.poll(t)
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"})
	ctx := context.Background()
	m, err := h.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := lineOf(m); !slices.Contains(got, "DEV-31: next in line") {
		t.Fatalf("merge line = %q, want DEV-31 next", got)
	}
	evs, err := h.st.ListKindEvents(ctx, h.run.ID, EventLineWaitCycle)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Subject != "DEV-31" || !strings.Contains(evs[0].Body, "DEV-28") {
		t.Errorf("events %+v, want one saying DEV-31 goes before DEV-28, which waits for it", evs)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if !slices.Equal(h.prs.merges, []int{10}) {
		t.Errorf("merged %v, want #10", h.prs.merges)
	}
}

// The wait may run through others: DEV-28 waits for DEV-32 to merge, which
// waits for DEV-31 to merge, so DEV-28 never holds DEV-31 either.
func TestInOrderATicketWaitingThroughAnotherNeverHoldsIt(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, screen, nil, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateQueued, Waits: "waiting for DEV-32 to merge"})
	setTicket(t, h, store.Ticket{Key: "DEV-32", State: scheduler.StateQueued, Waits: "waiting for DEV-40, DEV-31 to merge"})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, nil)
}

// A ticket held for anything else still holds the one that shares its
// surface: only a wait for that one to merge lets it pass.
func TestInOrderATicketWaitingForAnotherMergeStillHolds(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, screen, nil, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateQueued, Waits: "waiting for DEV-40 to merge"})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{11}, map[string]string{
		"DEV-31": "ci: waits on DEV-28 (no pull request yet), which stepped out of the merge line (queued: waiting for DEV-40 to merge): they share the surface screen",
	})
}

// A blocker the plan names counts as a wait though the ticket is held for
// something else, and the walk ends on a loop that never reaches the pull
// request.
func TestWaitPathFollowsPlanBlockers(t *testing.T) {
	t.Parallel()
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-28", DependsOn: []string{"DEV-32"}}, {Key: "DEV-31"}, {Key: "DEV-32"}}, nil)
	line := []openPR{
		{ticket: store.Ticket{Key: "DEV-28", Waits: "Docker's daemon was out of reach"}, plan: &p},
		{ticket: store.Ticket{Key: "DEV-31"}, plan: &p},
		{ticket: store.Ticket{Key: "DEV-32", Waits: scheduler.MergeWaitText([]string{"DEV-31"})}, plan: &p},
		{ticket: store.Ticket{Key: "DEV-40", Waits: scheduler.ConflictWaitText("DEV-41", "api")}},
		{ticket: store.Ticket{Key: "DEV-41", Waits: scheduler.ConflictWaitText("DEV-40", "api")}},
	}
	waits := lineWaits(line)
	if got, want := waitPath(waits, "DEV-28", "DEV-31"), "DEV-28 is blocked by DEV-32, which waits for DEV-31 to merge"; got != want {
		t.Errorf("waitPath = %q, want %q", got, want)
	}
	if got := waitPath(waits, "DEV-40", "DEV-31"); got != "" {
		t.Errorf("waitPath = %q, want none", got)
	}
}

// The cycle may run through waits of every kind: DEV-31 has an open pull
// request, DEV-32 waits for it to merge, and DEV-28, which shares a
// surface with DEV-31 and has no pull request, is blocked by DEV-32. So
// DEV-28 waits on DEV-31 through its blocker, and DEV-31 is next and
// merges.
func TestInOrderATicketWaitingThroughItsBlockerNeverHoldsIt(t *testing.T) {
	t.Parallel()
	blocked := func(k string) plan.Ticket {
		t := screen(k)
		if k == "DEV-28" {
			t.DependsOn = []string{"DEV-32"}
		}
		return t
	}
	h := planLineFixture(t, pack.MergeInOrder, blocked, nil, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateQueued, Waits: "waits for its blocker DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-32", State: scheduler.StateQueued, Waits: scheduler.MergeWaitText([]string{"DEV-31"})})
	h.poll(t)
	ctx := context.Background()
	m, err := h.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := lineOf(m); !slices.Contains(got, "DEV-31: next in line") {
		t.Fatalf("merge line = %q, want DEV-31 next", got)
	}
	evs, err := h.st.ListKindEvents(ctx, h.run.ID, EventLineWaitCycle)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "DEV-28 waits for its blocker DEV-32, which waits for DEV-31 to merge") {
		t.Errorf("events %+v, want one naming the path through DEV-32", evs)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if !slices.Equal(h.prs.merges, []int{10}) {
		t.Errorf("merged %v, want #10", h.prs.merges)
	}
}
