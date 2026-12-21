package plan

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A planned ticket carries a sum of its criteria, so a later change to
// them can be told from the plan; a description with none sums as empty.
func TestPlannerKeepsASumOfEachTicketsCriteria(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}}
	tickets := samplePlanTickets()
	tickets[1].Description = "## Acceptance criteria\n- the API returns totals"
	p, err := newPlanner(t, st, r.ID, rt, t.TempDir()).Plan(ctx, tickets)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := p.Ticket("BILL-12")
	if e.Criteria == "" || e.Criteria != CriteriaSum(tickets[1].Description) {
		t.Errorf("BILL-12's criteria sum = %q, want %q", e.Criteria, CriteriaSum(tickets[1].Description))
	}
	if CriteriaSum("Some context.\n\n## Acceptance criteria\n- the API returns totals\n\n## Notes\nOther text") != e.Criteria {
		t.Error("text outside the criteria changed the sum")
	}
	if CriteriaSum("## Acceptance criteria\n- the API returns totals in cents") == e.Criteria {
		t.Error("changed criteria kept the sum")
	}
	if CriteriaSum("no criteria here") != "" {
		t.Error("a description with no criteria has a sum")
	}
}

// Rerunning a ticket of an approved plan records, in a new run, a plan of
// that ticket alone: the same repo, surfaces, naming and bases, its entry
// as it was approved, and its edges, so the run builds it as approved.
func TestRerunPlansOneTicketAsItWasApproved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	old := Derive(sampleSurfaces, threeTickets(), nil)
	old.Base, old.SurfaceMap, old.Naming = "dev", "docs/surfaces/p.json", &Naming{Note: "from CLAUDE.md"}
	for i := range old.Tickets {
		old.Tickets[i].Branch, old.Tickets[i].Repo = "afm/"+old.Tickets[i].Key, "o/r"
	}
	old.Picked = []string{"BILL-13", "BILL-12", "BILL-14"}
	next, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "ana", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Rerun(ctx, st, next.ID, old, "BILL-13")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := got.Ticket("BILL-13")
	if len(got.Tickets) != 1 || !ok || e.Branch != "afm/BILL-13" || e.Repo != "o/r" || !slices.Equal(e.Consumes, []string{"billing.invoice-api"}) {
		t.Errorf("rerun plan tickets = %+v, want BILL-13 alone as approved", got.Tickets)
	}
	if !slices.Equal(got.Order, []string{"BILL-13"}) || !slices.Equal(got.Picked, []string{"BILL-13"}) || len(got.ConflictSets) != 0 {
		t.Errorf("rerun plan order %v, picked %v, conflicts %v; want BILL-13 alone", got.Order, got.Picked, got.ConflictSets)
	}
	if got.Base != "dev" || got.SurfaceMap != old.SurfaceMap || got.Naming == nil || len(got.Surfaces) != len(old.Surfaces) {
		t.Errorf("rerun plan = %+v; want the old plan's base, map, naming and surfaces", got)
	}
	checkRerunRecorded(t, st, next.ID, len(old.Surfaces))
	if _, err := Rerun(ctx, st, r.ID, old, "BILL-99"); !errors.Is(err, ErrNotPlanned) {
		t.Errorf("Rerun of a ticket not in the plan = %v, want ErrNotPlanned", err)
	}
}

// checkRerunRecorded checks run id has the rerun's plan, waiting for its
// approval, its surfaces and BILL-13's edge.
func checkRerunRecorded(t *testing.T, st *store.Store, id int64, surfaces int) {
	t.Helper()
	ctx := context.Background()
	saved, err := st.GetPlan(ctx, id)
	if err != nil || saved.Approved() {
		t.Fatalf("saved rerun plan = %+v, %v; want one, not yet approved", saved, err)
	}
	if loaded, err := Load(saved.Body); err != nil || len(loaded.Tickets) != 1 {
		t.Errorf("saved rerun plan = %+v, %v", loaded, err)
	}
	if ss, _ := st.ListSurfaces(ctx, id); len(ss) != surfaces {
		t.Errorf("rerun run's surfaces = %+v, want the plan's %d", ss, surfaces)
	}
	if consumers, _ := st.ConsumersOf(ctx, id, "billing.invoice-api"); !slices.Equal(consumers, []string{"BILL-13"}) {
		t.Errorf("rerun run's consumers = %v, want BILL-13", consumers)
	}
}
