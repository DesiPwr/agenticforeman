package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// moveReplies has o/api's enrich surface and o/web's pages, and classifies
// XY-3770 against whichever its repo offers.
func moveReplies(pr *placeRun) func(req runtime.Request) string {
	return func(req runtime.Request) string {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, placeQuestion):
			return `{"choices": {"repo": "o/api", "confidence": "unsure"}, "reason": "names nothing either repo has"}`
		case strings.Contains(q, surfacesQuestion) && req.Dir == pr.api:
			return `{"surfaces": [{"name": "enrich", "paths": ["convoy/**"]}], "reason": "r"}`
		case strings.Contains(q, surfacesQuestion) && req.Dir == pr.web:
			return `{"surfaces": [{"name": "pages", "paths": ["src/pages/**"], "design": true}], "reason": "r"}`
		case strings.Contains(q, "How does XY-3770") && strings.Contains(q, "- pages:"):
			return `{"choices": {"surface:pages": "produces", "size": "M"}, "builds_on": ["W-2"], "reason": "r"}`
		case strings.Contains(q, "How does XY-3770"):
			return `{"choices": {"surface:enrich": "produces", "size": "S"}, "builds_on": [], "reason": "r"}`
		case strings.Contains(q, "How does W-2"):
			return `{"choices": {"surface:pages": "produces", "size": "S"}, "builds_on": [], "reason": "r"}`
		}
		return "no reply scripted"
	}
}

var moveTickets = []Ticket{
	{Key: "XY-3770", Title: "Enrich fleets", Description: "Change convoy/internal/modules/enrichorder so records carry a fleet."},
	{Key: "W-2", Title: "Fleet page", Repo: "o/web", RepoWhy: "its Repo: line"},
}

// A person moves a ticket to another repo before approving: it is
// classified again against that repo's surfaces, and the plan re-derived.
func TestMovingATicketClassifiesItAgainInItsNewRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, "")
	pr.rt.reply = moveReplies(pr)
	p := pr.plan(t, moveTickets...)
	if e, _ := p.Ticket("XY-3770"); e.Repo != "o/api" || !slices.Equal(e.Produces, []string{"enrich"}) {
		t.Fatalf("before the move XY-3770 = %+v, want it producing o/api's enrich", e)
	}
	if len(p.Repos) != 2 || p.Repos[1].GitHubRepo != "o/web" || p.Repos[1].Dir != pr.web {
		t.Fatalf("plan repos = %+v, want both with their clones", p.Repos)
	}
	moved, err := pr.planner(t).Move(ctx, p, Ticket{Key: "XY-3770", Title: "Enrich fleets", Repo: "o/web", RepoWhy: "set by naresh"}, "naresh")
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	e, _ := moved.Ticket("XY-3770")
	if e.Repo != "o/web" || e.RepoWhy != "set by naresh" || !slices.Equal(e.Produces, []string{"pages"}) || e.Size != SizeM ||
		!slices.Equal(e.WaitsForTickets, []string{"W-2"}) {
		t.Errorf("after the move XY-3770 = %+v, want it in o/web producing pages, size M, waiting for W-2", e)
	}
	if !slices.ContainsFunc(moved.ConflictSets, func(cs ConflictSet) bool { return cs.Surface == "pages" && len(cs.Tickets) == 2 }) {
		t.Errorf("conflict sets = %+v, want XY-3770 and W-2 on pages", moved.ConflictSets)
	}
	if !slices.Equal(moved.Repos, p.Repos) || moved.SurfaceMaps == nil || moved.Naming == nil {
		t.Errorf("the move lost the plan's repos, maps or naming: %+v", moved)
	}
	checkMoveRecorded(t, pr)
	checkMoveRefused(t, pr, moved)
}

// checkMoveRecorded checks the store keeps XY-3770's move to o/web: the
// saved plan and its edges.
func checkMoveRecorded(t *testing.T, pr *placeRun) {
	t.Helper()
	ctx := context.Background()
	saved, err := pr.st.GetPlan(ctx, pr.runID)
	if err != nil || !strings.Contains(saved.Body, "set by naresh") {
		t.Errorf("saved plan = %v, %v; want the move kept", saved.Body, err)
	}
	if got, err := pr.st.ProducersOf(ctx, pr.runID, "o/api:enrich"); err != nil || len(got) != 0 {
		t.Errorf("producers of o/api:enrich = %v, %v; want the old edge gone", got, err)
	}
	if got, err := pr.st.ProducersOf(ctx, pr.runID, "o/web:pages"); err != nil || !slices.Equal(got, []string{"W-2", "XY-3770"}) {
		t.Errorf("producers of o/web:pages = %v, %v; want both", got, err)
	}
}

// checkMoveRefused checks a move to a repo the run lacks, or of a ticket
// the plan lacks, is refused.
func checkMoveRefused(t *testing.T, pr *placeRun, p Plan) {
	t.Helper()
	ctx := context.Background()
	if _, err := pr.planner(t).Move(ctx, p, Ticket{Key: "XY-3770", Repo: "o/elsewhere"}, "naresh"); err == nil {
		t.Error("moved a ticket to a repo the run does not hold")
	}
	if _, err := pr.planner(t).Move(ctx, p, Ticket{Key: "NOPE-1", Repo: "o/web"}, "naresh"); err == nil {
		t.Error("moved a ticket the plan does not have")
	}
}

// A ticket held because the architect could not place it is planned once
// a person picks its repo.
func TestPickingAHeldTicketsRepoPlansIt(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, "")
	pr.rt.reply = moveReplies(pr)
	p := pr.plan(t, Ticket{Key: "XY-3770", Title: "Enrich fleets", Description: "Make fleets better."}, moveTickets[1])
	if _, held := p.Held("XY-3770"); !held {
		t.Fatalf("XY-3770 is not held: %+v", p)
	}
	moved, err := pr.planner(t).Move(context.Background(), p, Ticket{Key: "XY-3770", Title: "Enrich fleets", Repo: "o/web", RepoWhy: "set by naresh"}, "naresh")
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if _, held := moved.Held("XY-3770"); held {
		t.Error("XY-3770 is still held")
	}
	// The repo question is closed with the repo picked, so no run holds
	// the ticket for it.
	ds, err := pr.st.TicketPersonDecisions(context.Background(), "XY-3770")
	if err != nil || len(ds) != 1 {
		t.Fatalf("decisions = %+v, %v; want the one repo question", ds, err)
	}
	if d := ds[0]; d.State != store.PersonDecisionAnswered || d.Options[d.Answer-1] != "o/web" || d.AnsweredBy != "naresh" || d.AppliedAt.IsZero() {
		t.Errorf("repo question = %+v, want it answered o/web by naresh and applied", d)
	}
	if _, holds := decision.Holding(ds, "XY-3770"); holds {
		t.Error("the repo question still holds XY-3770")
	}
	if e, ok := moved.Ticket("XY-3770"); !ok || e.Repo != "o/web" || !slices.Contains(moved.Order, "XY-3770") {
		t.Errorf("XY-3770 = %+v (planned %v), want it planned in o/web", e, ok)
	}
}
