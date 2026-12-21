package plan

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// joinReplies classifies W-2 and XY-3770 as moveReplies does, and XY-4541,
// filed after planning, as building on W-2 in o/web's pages.
func joinReplies(pr *placeRun) func(req runtime.Request) string {
	moved := moveReplies(pr)
	return func(req runtime.Request) string {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, "Which of the run's repos is XY-4541"):
			return `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "a page"}`
		case strings.Contains(q, "How does XY-4541"):
			return `{"choices": {"surface:pages": "consumes", "size": "S"}, "builds_on": ["W-2"], "reason": "r"}`
		}
		return moved(req)
	}
}

// A ticket filed under the epic after planning is
// placed in the plan as the planner places any: its repo, surfaces, size and
// what it builds on, with the plan's order derived again and recorded.
func TestJoiningATicketPlacesItInTheApprovedPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	pr.rt.reply = joinReplies(pr)
	p := pr.plan(t, moveTickets...)
	p.TakesEpic = true
	joined, err := pr.planner(t).Join(ctx, p, Ticket{Key: "XY-4541", Title: "Fleet filter", Description: "Filter fleets.", DependsOn: []string{"XY-3770"}})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	e, ok := joined.Ticket("XY-4541")
	if !ok || e.Repo != "o/web" || !slices.Equal(e.Consumes, []string{"pages"}) || e.Size != SizeS || e.Branch == "" {
		t.Fatalf("XY-4541 = %+v, want it planned in o/web consuming pages, size S, with a branch", e)
	}
	if !slices.Contains(e.WaitsForTickets, "XY-3770") || !slices.Contains(e.WaitsForTickets, "W-2") {
		t.Errorf("XY-4541 waits for %v, want its blocker XY-3770 and W-2, which it builds on", e.WaitsForTickets)
	}
	if e.Joined != 1 {
		t.Errorf("XY-4541 joined as %d, want 1, the first to join, so tickets planned before it wait on none of its contracts", e.Joined)
	}
	if !slices.Contains(joined.Order, "XY-4541") || len(joined.Order) != 3 {
		t.Errorf("order = %v, want all three tickets", joined.Order)
	}
	if !joined.TakesEpic || !slices.Equal(joined.Repos, p.Repos) || joined.Naming == nil || joined.SurfaceMaps == nil {
		t.Errorf("the join lost what the plan was approved with: %+v", joined)
	}
	saved, err := pr.st.GetPlan(ctx, pr.runID)
	if err != nil {
		t.Fatal(err)
	}
	var back Plan
	if err := json.Unmarshal([]byte(saved.Body), &back); err != nil || !back.Planned("XY-4541") {
		t.Errorf("saved plan does not plan XY-4541 (%v): %s", err, saved.Body)
	}
	if len(e.JoinedAfter) != 0 {
		t.Errorf("XY-4541 joined after %v, want none: no pull request was open", e.JoinedAfter)
	}
	if _, err := pr.planner(t).Join(ctx, joined, Ticket{Key: "XY-4541"}); err == nil {
		t.Error("joining a planned ticket again was not refused")
	}
}

// A join keeps the tracker links the run recorded for its order
// and the contract links earlier runs of the epic wrote, in the plan it
// returns and the one it saves, so the scheduler, which takes the joined
// plan, still does not read afm's contract links back as blockers.
func TestAJoinKeepsTheRunsTrackerLinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	pr.rt.reply = joinReplies(pr)
	p := pr.plan(t, moveTickets...)
	own := OrderLink{Blocker: "W-2", Ticket: "XY-3770", Why: "XY-3770 uses the api contract, which W-2 writes"}
	earlier := OrderLink{Blocker: "XY-1", Ticket: "XY-3770", Kind: OrderContract, Why: "XY-3770 uses the grants contract, which XY-1 writes"}
	disagree := OrderLink{Blocker: "XY-2", Ticket: "W-2", Kind: OrderBuildsOn, Why: "W-2 builds on XY-2's code, which must merge first"}
	p.OrderLinks, p.EarlierContractLinks, p.OrderDisagrees, p.OrderLinked = []OrderLink{own}, []OrderLink{earlier}, []OrderLink{disagree}, true
	joined, err := pr.planner(t).Join(ctx, p, Ticket{Key: "XY-4541", Title: "Fleet filter", Description: "Filter fleets."})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	saved, err := pr.st.GetPlan(ctx, pr.runID)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Load(saved.Body)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]Plan{"joined": joined, "saved": back} {
		if !got.ContractLink("W-2", "XY-3770") || !got.ContractLink("XY-1", "XY-3770") {
			t.Errorf("%s plan lost afm's contract links: own %+v, earlier %+v", name, got.OrderLinks, got.EarlierContractLinks)
		}
		if !got.OrderLinked || !slices.Equal(got.OrderDisagrees, []OrderLink{disagree}) {
			t.Errorf("%s plan: order linked %v, disagreements %+v; want both kept", name, got.OrderLinked, got.OrderDisagrees)
		}
	}
}

// One the architect cannot classify is held in the plan for a person,
// not lost and not built.
func TestAJoiningTicketTheArchitectCannotClassifyIsHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	moved := moveReplies(pr)
	pr.rt.reply = func(req runtime.Request) string {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, "Which of the run's repos is XY-4541"):
			return `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "a page"}`
		case strings.Contains(q, "How does XY-4541"):
			return `{"choices": {"surface:pages": "owns", "size": "M"}, "reason": "r"}`
		}
		return moved(req)
	}
	p := pr.plan(t, moveTickets...)
	joined, err := pr.planner(t).Join(ctx, p, Ticket{Key: "XY-4541", Title: "Fleet filter"})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if joined.Planned("XY-4541") {
		t.Error("XY-4541 is planned, want it held")
	}
	if why, held := joined.Held("XY-4541"); !held || !strings.Contains(why, "person") {
		t.Errorf("XY-4541 held = %v (%q), want held for a person", held, why)
	}
}

// A ticket that joins while others' pull requests are open records them, so
// the plan, afm merge and the merge line put it after them. One
// the plan does not hold is dropped.
func TestAJoiningTicketRecordsThePullRequestsOpenWhenItJoined(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	pr.rt.reply = joinReplies(pr)
	p := pr.plan(t, moveTickets...)
	joined, err := pr.planner(t).Join(ctx, p, Ticket{Key: "XY-4541", Title: "Fleet filter", JoinedAfter: []string{"W-2", "DEV-9"}})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	e, _ := joined.Ticket("XY-4541")
	if !slices.Equal(e.JoinedAfter, []string{"W-2"}) {
		t.Errorf("XY-4541 joined after %v, want W-2 alone: DEV-9 is not in the plan", e.JoinedAfter)
	}
}
